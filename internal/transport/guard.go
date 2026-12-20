// gate:file guard
package transport

import (
	"net"
	"net/http"
	"strings"
)

func Guard(bound, alias string, tls bool, protected http.Handler) (http.Handler, error) {
	_, port, err := net.SplitHostPort(bound)
	if err != nil {
		return nil, err
	}
	scheme := "http"
	if tls {
		scheme = "https"
	}
	allowed := map[string]bool{strings.ToLower(bound): true}
	if alias != "" {
		allowed[net.JoinHostPort(strings.ToLower(alias), port)] = true
	}
	if scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		for authority := range allowed {
			if name, _, err := net.SplitHostPort(authority); err == nil {
				allowed[strings.TrimSuffix(net.JoinHostPort(name, ""), ":")] = true
			}
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.EscapedPath() != "/mcp" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			http.NotFound(w, r)
			return
		}
		host := strings.ToLower(r.Host)
		origins := r.Header.Values("Origin")
		validOrigin := len(origins) == 0 || len(origins) == 1 && strings.EqualFold(origins[0], scheme+"://"+host)
		if !allowed[host] || (tls) != (r.TLS != nil) || !validOrigin || strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			http.Error(w, "forbidden source", http.StatusForbidden)
			return
		}
		if len(r.Header.Values("Authorization")) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "one bearer identity required", http.StatusUnauthorized)
			return
		}
		protected.ServeHTTP(w, r)
	}), nil
}
