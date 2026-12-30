package openai

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type answers func(*http.Request) (int, string)

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := a(r)
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

const alibabaNames = `{"data":[{"id":"deepseek-v4.1-flash"},{"id":"qwen3-coder-flash"},{"id":"wan-image"},{"id":"not-in-the-other-list"}]}`

const alibabaPrices = `{"code":null,"success":true,"output":{"total":3,"page_no":1,"page_size":100,"models":[
{"model":"deepseek-v4.1-flash","name":"DeepSeek V4.1 Flash","prices":[
 {"range_name":"Off-peak","prices":[{"type":"input_token","price":"0.15","price_unit":"Per 1M tokens"},{"type":"output_token","price":"0.6","price_unit":"Per 1M tokens"},{"type":"input_token_cache","price":"0.003","price_unit":"Per 1M tokens"}]},
 {"range_name":"Peak","prices":[{"type":"input_token","price":"0.3","price_unit":"Per 1M tokens"},{"type":"output_token","price":"1.2","price_unit":"Per 1M tokens"},{"type":"input_token_cache","price":"0.006","price_unit":"Per 1M tokens"},{"type":"input_token_cache_creation_5m","price":"9","price_unit":"Per 1M tokens"},{"type":"input_token","price":"7","price_unit":"Per 1K tokens"}]}],
 "inference_metadata":{"request_modality":["Text","Image"],"response_modality":["Text"]},"model_info":{"context_window":1000000,"max_output_tokens":65536}},
{"model":"qwen3-coder-flash","prices":[
 {"range_name":"32k<Input<=128k","prices":[{"type":"input_token","price":0.5,"price_unit":"per million tokens"},{"type":"output_token","price":2.5,"price_unit":"per million tokens"}]},
 {"range_name":"Input<=32k","prices":[{"type":"input_token","price":0.3,"price_unit":"per million tokens"},{"type":"output_token","price":1.5,"price_unit":"per million tokens"}]}],
 "model_info":{"context_window":null,"max_output_tokens":null}},
{"model":"wan-image","prices":[],"inference_metadata":{"response_modality":["Image"]}}]}}`

// Alibaba's chat list gives names alone; prices and room come from its other
// list. Without that one the names stay, and no price is made up.
func TestAlibabasPricesComeFromItsOtherList(t *testing.T) {
	for name, c := range map[string]struct {
		address string
		code    int
		priced  bool
		models  int
	}{
		"workspace":     {"https://ws-abc.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1", 200, true, 3},
		"shared":        {AlibabaURL, 200, true, 3},
		"no other list": {AlibabaURL, 404, false, 4},
		"yuan":          {"https://dashscope.aliyuncs.com/compatible-mode/v1", 200, false, 3},
	} {
		var asked []string
		client, err := New(Config{BaseURL: c.address, APIKey: "test-value", Client: &http.Client{Transport: answers(func(r *http.Request) (int, string) {
			asked = append(asked, r.URL.Path)
			if r.Header.Get("Authorization") != "Bearer test-value" {
				t.Errorf("%s: asked without the key", name)
			}
			if strings.HasPrefix(r.URL.Path, "/api/v1/") {
				return c.code, alibabaPrices
			}
			return 200, alibabaNames
		})}})
		if err != nil {
			t.Fatal(err)
		}
		models, err := client.Models(context.Background())
		if err != nil || len(models) != c.models || len(asked) != 2 {
			t.Fatalf("%s: %d models, %v, asked %q", name, len(models), err, asked)
		}
		deep, coder := models[0], models[1]
		if !c.priced {
			if yuan := deep.Pricing.Yuan; (yuan == "¥0.3 in / ¥1.2 out per 1M") != (name == "yuan") {
				t.Errorf("%s: shown as %q", name, yuan)
			}
			if coder.Pricing.Yuan != "" && !strings.HasPrefix(coder.Pricing.Yuan, "from ¥") {
				t.Errorf("%s: a price that grows is shown as %q", name, coder.Pricing.Yuan)
			}
			if deep.Pricing.Prompt != "" {
				t.Errorf("%s: a price was made up: %+v", name, deep.Pricing)
			}
			continue
		}
		if deep.Pricing.Prompt != "3e-07" || deep.Pricing.Completion != "1.2e-06" || deep.Pricing.Cached != "6e-09" || deep.ContextLength != 1000000 || deep.MaxOutput != 65536 || strings.Join(deep.Architecture.InputModalities, ",") != "text,image" {
			t.Errorf("%s: %+v", name, deep)
		}
		if coder.Pricing.Prompt != "3e-07" || len(coder.Pricing.Above) != 1 || coder.Pricing.Above[0].Over != 32000 || coder.Pricing.Above[0].Prompt != "5e-07" {
			t.Errorf("%s: %+v", name, coder.Pricing)
		}
	}
	for address, is := range map[string]bool{AlibabaURL + "/": true, "https://ws-1.eu-central-1.maas.aliyuncs.com/compatible-mode/v1/": true, "https://aliyuncs.com.evil.test/": false, "https://evil.test/dashscope.aliyuncs.com/": false} {
		if Alibaba(address) != is {
			t.Errorf("%s: %t", address, !is)
		}
	}
}
