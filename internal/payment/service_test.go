package payment

import "testing"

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
