package daemon

import (
	"errors"
	"net/http/httptest"
	"strconv"
	"testing"
)

// A stranger's wrong guesses hold up the stranger, not the owner's phone, and
// guesses from many places end the code.
func TestAStrangerCannotBlockPairing(t *testing.T) {
	p := NewPairManager(nil)
	code, err := p.Issue()
	if err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for range PairMaxWrong {
		_ = p.Check(wrong, "stranger")
	}
	if err := p.Check(code, "stranger"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("the stranger goes on guessing: %v", err)
	}
	if err := p.Check(code, "owner"); err != nil {
		t.Errorf("the owner is held up: %v", err)
	}
	code, _ = p.Issue()
	for i := range PairMaxGuesses {
		_ = p.Check(map[bool]string{true: "222222", false: wrong}[code == wrong], strconv.Itoa(i))
	}
	if err := p.Check(code, "owner"); !errors.Is(err, ErrCodeExpired) {
		t.Errorf("the code outlived %d guesses: %v", PairMaxGuesses, err)
	}
}

func TestTheSenderIsTheOneTailscaleNames(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/pair", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-For", "9.9.9.9, 100.64.0.7")
	if got := sender(r); got != "100.64.0.7" {
		t.Errorf("sender %q", got)
	}
	r.RemoteAddr = "192.0.2.1:5000"
	if got := sender(r); got != "192.0.2.1" {
		t.Errorf("a name anyone can write was believed: %q", got)
	}
}
