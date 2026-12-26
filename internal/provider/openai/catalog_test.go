package openai

import (
	"errors"
	"math"
	"testing"
)

// Each line is how a real provider writes one model.
func TestEveryProvidersListIsRead(t *testing.T) {
	for _, c := range []struct {
		name, list string
		in, out    float64 // dollars for a million; negative: unit not certain, or not shared
		context    int
	}{
		{"openrouter", `{"data":[{"id":"a","context_length":1000,"pricing":{"prompt":"0.00000015","completion":"0.0000006"}}]}`, 0.15, 0.6, 1000},
		{"free", `{"data":[{"id":"a","pricing":{"prompt":"0","completion":"0"}}]}`, 0, 0, 0},
		{"nvidia", `{"object":"list","data":[{"id":"a","owned_by":"x","context_window":1048576}]}`, -1, -1, 1048576},
		{"deepinfra", `{"data":[{"id":"a","metadata":{"context_length":262144,"pricing":{"input_tokens":0.1,"output_tokens":0.95}}}]}`, 0.1, 0.95, 262144},
		{"chutes", `{"data":[{"id":"a","pricing":{"prompt":0.032,"completion":0.117},"context_length":262144}]}`, -1, -1, 262144},
		{"novita", `{"data":[{"id":"a","pricing":{"prompt":{"price_per_m":3000,"price_per_m_decimal":"0.3"},"completion":{"price_per_m_decimal":"1.2"}}}]}`, 0.3, 1.2, 0},
		{"together", `[{"id":"a","type":"chat","context_length":131072,"pricing":{"hourly":0,"input":0.88,"output":0.88,"base":0,"finetune":0}}]`, 0.88, 0.88, 131072},
		{"bare list", `[{"id":"a","context_length":8192,"pricing":{"input":0.2,"output":0.2}}]`, -1, -1, 8192},
		{"a quoted price for a thousand", `{"data":[{"id":"a","pricing":{"prompt":"0.03","completion":"0.06"}}]}`, -1, -1, 0},
		{"odd fields", `{"data":[{"id":"a","pricing":"ask us","context_length":"long","architecture":[]}]}`, -1, -1, 0},
	} {
		models, err := decodeModels([]byte(c.list))
		if err != nil || len(models) != 1 || models[0].ID != "a" || models[0].ContextLength != c.context {
			t.Errorf("%s: %+v %v", c.name, models, err)
			continue
		}
		in, inErr := models[0].Pricing.Prompt.Float64()
		out, outErr := models[0].Pricing.Completion.Float64()
		if c.in < 0 {
			if inErr == nil || outErr == nil {
				t.Errorf("%s: a price was made up: %v %v", c.name, in, out)
			}
		} else if inErr != nil || outErr != nil || math.Abs(in*1e6-c.in) > 1e-9 || math.Abs(out*1e6-c.out) > 1e-9 {
			t.Errorf("%s: $%v in, $%v out", c.name, in*1e6, out*1e6)
		}
	}
	for _, page := range []string{"<html>", `{"ok":true}`, `{"data":"x"}`} {
		if _, err := decodeModels([]byte(page)); !errors.Is(err, ErrNoList) {
			t.Errorf("%s: %v", page, err)
		}
	}
}

// The longest reply is read the way OpenRouter lists it.
func TestTheLongestReplyIsReadFromTheList(t *testing.T) {
	models, err := decodeModels([]byte(`{"data":[{"id":"a","context_length":1048576,"top_provider":{"context_length":1048576,"max_completion_tokens":943718,"is_moderated":false}},{"id":"b","top_provider":{"max_completion_tokens":null}}]}`))
	if err != nil || len(models) != 2 || models[0].MaxOutput != 943718 || models[1].MaxOutput != 0 {
		t.Fatalf("%v %+v", err, models)
	}
}
