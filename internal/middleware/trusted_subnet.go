package middleware

import (
	"net"
	"net/http"
)

const (
	xRealIPHeader = "X-Real-IP"
)

// RequireTrustedSubnet возвращает middleware, пропускающую запрос только если
// IP-адрес из заголовка X-Real-IP входит в доверенную подсеть subnet.
// Если заголовок отсутствует, не парсится или адрес вне подсети — отвечает 403.
// При nil-подсети проверка отключена.
func RequireTrustedSubnet(subnet *net.IPNet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			xRealIP := r.Header.Get(xRealIPHeader)
			ip := net.ParseIP(xRealIP)
			if ip == nil {
				http.Error(w, "", http.StatusForbidden)
				return
			}

			if !subnet.Contains(ip) {
				http.Error(w, "", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
