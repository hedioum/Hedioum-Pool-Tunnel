package client

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Place is where the internet believes the exit address is.
type Place struct {
	Country string `json:"country"` // ISO code
	City    string `json:"city,omitempty"`
	Network string `json:"network,omitempty"` // who the address belongs to
}

// placeSources are asked in turn, always through the tunnel: they learn the server's
// address, which every site sees anyway, and never the user's.
var placeSources = []struct {
	url   string
	parse func([]byte) Place
}{
	{"https://ipinfo.io/json", func(b []byte) Place {
		var r struct{ Country, City, Org string }
		_ = json.Unmarshal(b, &r)
		if as, name, ok := strings.Cut(r.Org, " "); ok && strings.HasPrefix(as, "AS") {
			r.Org = name
		}
		return Place{r.Country, r.City, r.Org}
	}},
	{"https://www.cloudflare.com/cdn-cgi/trace", func(b []byte) Place {
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			if c, ok := strings.CutPrefix(sc.Text(), "loc="); ok {
				return Place{Country: c}
			}
		}
		return Place{}
	}},
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// findPlace returns nil when nobody can tell; the connection does not depend on it.
func findPlace(ctx context.Context, c *http.Client) *Place {
	for range 2 {
		for _, s := range placeSources {
			if p := askPlace(ctx, c, s.url, s.parse); p != nil {
				return p
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(20 * time.Second):
		}
	}
	return nil
}

func askPlace(ctx context.Context, c *http.Client, url string, parse func([]byte) Place) *Place {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "curl/8") // ipinfo answers browsers with a web page
	resp, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	p := parse(b)
	if !countryCode.MatchString(p.Country) || p.Country == "XX" {
		return nil
	}
	p.City, p.Network = shorten(p.City), shorten(p.Network)
	return &p
}

// shorten keeps a label from a stranger printable and short.
func shorten(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if r := []rune(s); len(r) > 40 {
		return string(r[:39]) + "…"
	}
	return s
}
