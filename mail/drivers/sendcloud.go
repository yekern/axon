//go:build (!axon_core && !axon_no_mail_sendcloud) || axon_mail_sendcloud

package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yekern/axon/config"
)

// sendcloudDefaultEndpoint is SendCloud's v2 ordinary mail send endpoint.
const sendcloudDefaultEndpoint = "https://api.sendcloud.net/apiv2/mail/send"

type sendcloudSender struct {
	apiUser  string
	apiKey   string
	from     string
	endpoint string
	client   *http.Client
}

// sendcloudDriver registers the SendCloud vendor (HTTP API, no official Go SDK).
type sendcloudDriver struct{}

func (sendcloudDriver) Name() string { return "sendcloud" }

func (sendcloudDriver) Open(cfg *config.MailConfig) (Mailer, error) {
	if cfg == nil || cfg.SendCloud.APIUser == "" || cfg.SendCloud.APIKey == "" {
		return nil, errors.New("mail: sendcloud api_user and api_key are required")
	}
	return &sendcloudSender{
		apiUser:  cfg.SendCloud.APIUser,
		apiKey:   cfg.SendCloud.APIKey,
		from:     firstNonEmpty(cfg.From, cfg.SendCloud.From),
		endpoint: sendcloudDefaultEndpoint,
		client:   &http.Client{Timeout: 30 * time.Second},
	}, nil
}

type sendcloudResult struct {
	Result     bool   `json:"result"`
	StatusCode int    `json:"statusCode"`
	Message    string `json:"message"`
}

func (s *sendcloudSender) Send(ctx context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	from := firstNonEmpty(msg.From, s.from)
	if from == "" {
		return errors.New("mail: sendcloud from is required")
	}
	displayName, addr, err := splitAddress(from)
	if err != nil {
		return fmt.Errorf("mail: sendcloud invalid from %q: %w", from, err)
	}

	values := url.Values{}
	values.Set("apiUser", s.apiUser)
	values.Set("apiKey", s.apiKey)
	values.Set("from", addr)
	if displayName != "" {
		values.Set("fromName", displayName)
	}
	if len(msg.To) > 0 {
		values.Set("to", strings.Join(msg.To, ";"))
	}
	if len(msg.Cc) > 0 {
		values.Set("cc", strings.Join(msg.Cc, ";"))
	}
	if len(msg.Bcc) > 0 {
		values.Set("bcc", strings.Join(msg.Bcc, ";"))
	}
	values.Set("subject", msg.Subject)
	if msg.HTML != "" {
		values.Set("html", msg.HTML)
	}
	if msg.Text != "" {
		values.Set("plain", msg.Text)
	}
	if msg.ReplyTo != "" {
		values.Set("replyTo", msg.ReplyTo)
	}
	if h, err := headersJSON(msg.Headers); err != nil {
		return err
	} else if h != "" {
		values.Set("headers", h)
	}

	var body io.Reader
	var contentType string
	if len(msg.Attachments) > 0 {
		var cids []string
		for _, a := range msg.Attachments {
			if a.Inline {
				cids = append(cids, a.Filename)
			}
		}
		if len(cids) > 0 {
			values.Set("embeddedCid", strings.Join(cids, ";"))
		}
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, vs := range values {
			for _, v := range vs {
				if err := mw.WriteField(k, v); err != nil {
					return fmt.Errorf("mail: sendcloud form: %w", err)
				}
			}
		}
		for _, a := range msg.Attachments {
			field := "attachments"
			if a.Inline {
				field = "embeddedImage"
			}
			part, err := mw.CreateFormFile(field, a.Filename)
			if err != nil {
				return fmt.Errorf("mail: sendcloud attachment %q: %w", a.Filename, err)
			}
			if _, err := part.Write(a.Data); err != nil {
				return fmt.Errorf("mail: sendcloud attachment %q: %w", a.Filename, err)
			}
		}
		if err := mw.Close(); err != nil {
			return fmt.Errorf("mail: sendcloud form: %w", err)
		}
		body = &buf
		contentType = mw.FormDataContentType()
	} else {
		body = strings.NewReader(values.Encode())
		contentType = "application/x-www-form-urlencoded"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, body)
	if err != nil {
		return fmt.Errorf("mail: sendcloud request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)
	client := s.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("mail: sendcloud send: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("mail: sendcloud read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mail: sendcloud send: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var result sendcloudResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("mail: sendcloud decode response: %w", err)
	}
	if !result.Result {
		return fmt.Errorf("mail: sendcloud send: %d: %s", result.StatusCode, result.Message)
	}
	return nil
}
