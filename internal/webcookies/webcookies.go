// Package webcookies keeps a stored Cookie header current, as a browser does with its own cookies.
package webcookies

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

// Limit is the longest Cookie header an account may carry.
const Limit = 16384

// Renew returns the header with the cookies the response to it set or dropped for that host's root path. The login
// cookie itself is never dropped, so an odd answer cannot unlink the account.
func Renew(header string, response *http.Response, login string) string {
	if response.Request == nil {
		return header
	}
	host := strings.ToLower(response.Request.URL.Hostname())
	var kept []string
	for _, pair := range strings.Split(header, ";") {
		if pair = strings.TrimSpace(pair); pair != "" {
			kept = append(kept, pair)
		}
	}
	changed := false
	for _, c := range response.Cookies() {
		domain := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		if domain != "" && host != domain && !strings.HasSuffix(host, "."+domain) || c.Path != "" && c.Path != "/" {
			continue
		}
		over := c.MaxAge < 0 || c.MaxAge == 0 && !c.Expires.IsZero() && !c.Expires.After(time.Now())
		if c.Name == login && (over || c.Value == "" || c.Value == "DELETED") {
			continue
		}
		next, at := c.Name+"="+c.Value, -1
		if c.Quoted {
			next = c.Name + `="` + c.Value + `"`
		}
		for i := 0; i < len(kept); i++ {
			if name, _, _ := strings.Cut(kept[i], "="); name != c.Name {
				continue
			}
			if at < 0 && !over {
				at = i
				changed = changed || kept[i] != next
				kept[i] = next
				continue
			}
			kept, changed = slices.Delete(kept, i, i+1), true
			i--
		}
		if at < 0 && !over {
			kept, changed = append(kept, next), true
		}
	}
	renewed := strings.Join(kept, "; ")
	if !changed || renewed == "" || len(renewed) > Limit {
		return header
	}
	return renewed
}
