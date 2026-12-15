package middleware

import "testing"

func TestPublicPathMatchesExplicitRoutesOnly(t *testing.T) {
	public := []string{"/api/login", "/api/logout", "/api/init", "/api/dst-static", "/api/dst-static/img/a.png"}
	for _, path := range public {
		if !isPublicPath(path) {
			t.Errorf("%s should be public", path)
		}
	}
	private := []string{"/backup/restore", "/api/game/backup", "/api/user", "/api/dst-staticx", "/api/init/extra"}
	for _, path := range private {
		if isPublicPath(path) {
			t.Errorf("%s must not be public", path)
		}
	}
}
