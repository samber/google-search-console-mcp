package searchconsole

import "testing"

// A property of each kind.
const (
	domainID = "sc-domain:example.com"
	prefixID = "https://www.example.com/"
)

func TestValidProperty(t *testing.T) {
	t.Parallel()

	for s, want := range map[string]bool{
		domainID:                         true,
		prefixID:                         true,
		"http://example.com/blog/":       true,
		"sc-creator-profile:youtube/ada": true,
		"":                               false,
		"example.com":                    false,
		"https://www.example.com":        false,
		"https://www.example.com/blog":   false,
		"https://example.com/?a=/":       false,
		"https://user:pw@example.com/":   false,
		"ftp://example.com/":             false,
		"https:///":                      false,
		"sc-domain:":                     false,
		"sc-domain:example.com/blog":     false,
		"sc-domain:exam ple.com":         false,
		"sc-creator-profile:a\nb":        false,
	} {
		if got := ValidProperty(s); got != want {
			t.Errorf("ValidProperty(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestContains(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		property, url string
		want          bool
	}{
		{domainID, "https://example.com/a", true},
		{domainID, "http://blog.EXAMPLE.com", true},
		{domainID, "https://badexample.com/", false},
		{domainID, "https://example.com.evil.net/", false},
		{prefixID, "https://www.example.com", true},
		{prefixID, "https://WWW.example.com/a?b=c", true},
		{prefixID, "http://www.example.com/a", false},
		{prefixID, "https://example.com/a", false},
		{prefixID, "https://www.example.com:8443/a", false},
		{"https://www.example.com/blog/", "https://www.example.com/blog/a", true},
		{"https://www.example.com/blog/", "https://www.example.com/blogger", false},
		{prefixID, "://", false},
	} {
		if got := Contains(tc.property, tc.url); got != tc.want {
			t.Errorf("Contains(%q, %q) = %v, want %v", tc.property, tc.url, got, tc.want)
		}
	}
}
