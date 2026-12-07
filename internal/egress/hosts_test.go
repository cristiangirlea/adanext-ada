package egress

import "testing"

func TestCheck(t *testing.T) {
	for _, host := range []string{"localhost", "api.telegram.org", "*.discord.gg", "a-b.example.com", "*.slack.com", "X.Example.COM"} {
		if err := Check(host); err != nil {
			t.Errorf("Check(%q) = %v", host, err)
		}
	}
	for _, host := range []string{"", "*.", "*", "*.com", "**.example.com", "*.*.example.com", "a.*.example.com", "example.com.", ".example.com",
		"-a.example.com", "a-.example.com", "a_b.example.com", "example.com:443", "192.0.2.1", "::1", "[::1]", "a b.com", "exámple.com"} {
		if err := Check(host); err == nil {
			t.Errorf("Check(%q) accepted it", host)
		}
	}
}

func TestAllowed(t *testing.T) {
	list := []string{"api.telegram.org", "*.discord.gg", "Matrix.org"}
	for host, want := range map[string]bool{
		"api.telegram.org":                true,
		"API.Telegram.org.":               true,
		"gateway-us-east1-b.discord.gg":   true,
		"discord.gg":                      false,
		"a.b.discord.gg":                  false,
		"evil.discord.gg.example.com":     false,
		"matrix.org":                      true,
		"telegram.org":                    false,
		"xapi.telegram.org":               false,
		"api.telegram.org.example.com":    false,
		"*.discord.gg":                    false,
		"":                                false,
		"192.0.2.1":                       false,
		"gateway_us.discord.gg":           false,
		"api.telegram.org\x00.example.na": false,
	} {
		if got := Allowed(list, host); got != want {
			t.Errorf("Allowed(%q) = %t, want %t", host, got, want)
		}
	}
	if Allowed(nil, "api.telegram.org") {
		t.Error("an empty list lets a host in")
	}
}
