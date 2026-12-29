package load

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
)

// SelfTest finds out whether this machine can send the load. It runs twice the
// rate for a few seconds against a TLS server in the same process, which does
// nothing. That is harder than the real run, because the machine pays for both
// ends of each connection. The connections are opened before the clock starts:
// the server's half of each TLS handshake is the most expensive part of it, and
// in the real run the cloud pays for it.
func SelfTest(ctx context.Context, cfg Config) error {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	cfg.URL, cfg.Token, cfg.Retries = srv.URL, "", 0
	cfg.tls = srv.Client().Transport.(*http.Transport).TLSClientConfig
	cfg.warm = true
	cfg.Rate *= 2
	cfg.Requests = int(max(cfg.Rate*5, 1))
	res, _, err := Run(ctx, cfg)
	if err != nil {
		return err
	}
	if res.Failed > 0 || res.AchievedRate < 0.95*cfg.Rate || res.FromSchedule.P95 > 50 {
		return fmt.Errorf("this machine cannot send the load: asked for %.0f/s, reached %.0f/s, p95 %.1f ms, %d failures",
			cfg.Rate, res.AchievedRate, res.FromSchedule.P95, res.Failed)
	}
	return nil
}
