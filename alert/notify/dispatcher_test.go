package notify_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bldsoft/gost/alert/notify"
	"github.com/bldsoft/gost/alert/notify/channel/slack"
	"github.com/bldsoft/gost/alert/notify/channel/webhook"
	"github.com/bldsoft/gost/utils/poly"
)

func TestDispatcherWebhookHTTPClient(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, name := range []string{"default", "custom TLS client"} {
		t.Run(name, func(t *testing.T) {
			cfg := notify.DispatcherConfig{Webhook: &webhook.Config{}, SlackWebhook: &slack.WebhookConfig{}}
			var server *httptest.Server
			if name == "default" {
				server = httptest.NewServer(handler)
			} else {
				server = httptest.NewTLSServer(handler)
				cfg.HTTPClient = server.Client()
			}
			defer server.Close()

			dispatcher := notify.NewDispatcher(cfg)
			for _, receiver := range []notify.Receiver{webhook.Receiver{URL: server.URL}, slack.Receiver{URL: server.URL}} {
				err := dispatcher.Send(t.Context(), notify.Notification{Receiver: poly.Poly[notify.Receiver]{Value: receiver}})
				require.NoError(t, err, "%T", receiver)
			}
		})
	}
}
