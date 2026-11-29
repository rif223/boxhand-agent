package api

import (
	"path/filepath"
	"testing"
)

func TestCommonDir(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{"/srv/shop/web", "/srv/shop/web", "/srv/shop/web"},
		{"/srv/shop/web", "/srv/shop/web/jobs", "/srv/shop/web"},
		{"/srv/shop/web/jobs", "/srv/shop/web", "/srv/shop/web"},
		{"/srv/shop/web", "/srv/shop/worker", "/srv/shop"},
		{"/srv/shop/web", "/srv/shop/webhooks", "/srv/shop"},
	} {
		a, b, want := filepath.FromSlash(c.a), filepath.FromSlash(c.b), filepath.FromSlash(c.want)
		if got := commonDir(a, b); got != want {
			t.Errorf("commonDir(%s, %s) = %s, want %s", a, b, got, want)
		}
	}
}
