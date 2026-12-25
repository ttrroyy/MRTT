package webcookies

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRenew(t *testing.T) {
	const header = "remixsid=one; p=old; remixlang=0"
	for _, c := range []struct {
		name string
		set  []string
		want string
	}{
		{"nothing set", nil, header},
		{"same value", []string{"p=old"}, header},
		{"renewed", []string{"remixsid=two; Domain=.vk.ru; Path=/; Max-Age=100"}, "remixsid=two; p=old; remixlang=0"},
		{"added", []string{"s=1; Path=/"}, header + "; s=1"},
		{"dropped", []string{"p=x; Expires=Thu, 01 Jan 1970 00:00:01 GMT"}, "remixsid=one; remixlang=0"},
		{"the login cookie stays", []string{"remixsid=DELETED; Max-Age=0", "remixsid=; Path=/"}, header},
		{"another host", []string{"p=x; Domain=id.vk.ru"}, header},
		{"another path", []string{"p=x; Path=/other"}, header},
		{"too long", []string{"p=" + strings.Repeat("x", Limit)}, header},
	} {
		response := &http.Response{Header: http.Header{"Set-Cookie": c.set},
			Request: &http.Request{URL: &url.URL{Scheme: "https", Host: "login.vk.ru", Path: "/"}}}
		if got := Renew(header, response, "remixsid"); got != c.want {
			t.Errorf("%s: got %.80q", c.name, got)
		}
	}
}
