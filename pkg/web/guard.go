package web

import (
	"net"
	"net/http"
)

// Guard protects the loopback server from web pages in the user's browser.
// A request whose Host is not the listen address (or localhost, 127.0.0.1 or
// [::1] on the same port) gets 421, which stops DNS-rebinding reads. A POST
// whose Sec-Fetch-Site is not same-origin or none, or whose Origin is not an
// allowed host, gets 403, which stops cross-site refreshes. Requests without
// those headers (curl) pass.
func Guard(next http.Handler, listen string) http.Handler {
	allowed := map[string]bool{listen: true}
	if _, port, err := net.SplitHostPort(listen); err == nil {
		for _, h := range []string{"localhost", "127.0.0.1", "::1"} {
			allowed[net.JoinHostPort(h, port)] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] {
			http.Error(w, "misdirected request", http.StatusMisdirectedRequest)
			return
		}
		if r.Method == http.MethodPost {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, allowed) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func originAllowed(origin string, allowed map[string]bool) bool {
	const prefix = "http://"
	return len(origin) > len(prefix) && origin[:len(prefix)] == prefix && allowed[origin[len(prefix):]]
}
