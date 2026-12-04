package webhook

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/bldsoft/gost/alert/notify/channel"
)

type Webhook struct {
	Cfg        Config
	HTTPClient *http.Client
}

func NewWebhook(cfg Config) *Webhook {
	cfg = prepareWebhookConfig(cfg)

	return &Webhook{
		Cfg: cfg,
	}
}

func (w *Webhook) Send(ctx context.Context, receiver Receiver, msg channel.Message) error {
	body, mimeType := w.Cfg.BodyFormat(msg)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, receiver.URL, bytes.NewBuffer(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mimeType)

	resp, err := cmp.Or(w.HTTPClient, http.DefaultClient).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		body, err = io.ReadAll(resp.Body)
		if err != nil {
			return err
		}

		return fmt.Errorf("%d: %s", resp.StatusCode, string(body))
	}

	return nil
}
