package payment

import (
	"net/url"
	"testing"

	"github.com/google/uuid"
)

func TestValidate(t *testing.T) {
	cases := map[string]struct {
		request Request
		valid   bool
	}{
		"valid":             {Request{"4111111111111111", 100, "PKR"}, true},
		"bad check digit":   {Request{"4111111111111112", 100, "PKR"}, false},
		"short card":        {Request{"42", 100, "PKR"}, false},
		"letters in card":   {Request{"41111111x1111111", 100, "PKR"}, false},
		"zero amount":       {Request{"4111111111111111", 0, "PKR"}, false},
		"amount too large":  {Request{"4111111111111111", 1_000_000_000_000, "PKR"}, false},
		"unknown currency":  {Request{"4111111111111111", 100, "XXX"}, false},
		"lowercase refused": {Request{"4111111111111111", 100, "pkr"}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if err := c.request.Validate(); (err == nil) != c.valid {
				t.Fatalf("got %v, want valid=%v", err, c.valid)
			}
		})
	}
}

func TestParseFilter(t *testing.T) {
	for query, valid := range map[string]bool{
		"":                          true,
		"status=approved&limit=5":   true,
		"status=lost":               false,
		"limit=0":                   false,
		"limit=101":                 false,
		"after=1%20or%201":          false,
		"after=" + uuid.NewString(): true,
	} {
		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseFilter(values); (err == nil) != valid {
			t.Errorf("%q: got %v", query, err)
		}
	}
}
