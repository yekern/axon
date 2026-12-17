//go:build (!axon_core && !axon_no_mail_tencent) || axon_mail_tencent

package drivers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	tencentSes "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002"

	"github.com/yekern/axon/config"
)

// tencentMailAPI is the narrow SDK surface the tencent sender uses;
// *tencentSes.Client satisfies it and tests inject a fake.
type tencentMailAPI interface {
	SendEmailWithContext(ctx context.Context, req *tencentSes.SendEmailRequest) (*tencentSes.SendEmailResponse, error)
}

type tencentSender struct {
	api  tencentMailAPI
	from string
}

// tencentDriver registers the Tencent Cloud SES vendor.
type tencentDriver struct{}

func (tencentDriver) Name() string { return "tencent" }

func (tencentDriver) Open(cfg *config.MailConfig) (Mailer, error) {
	if cfg == nil || cfg.Tencent.SecretID == "" || cfg.Tencent.SecretKey == "" {
		return nil, errors.New("mail: tencent secret_id and secret_key are required")
	}
	region := cfg.Tencent.Region
	if region == "" {
		region = "ap-hongkong"
	}
	client, err := tencentSes.NewClientWithSecretId(cfg.Tencent.SecretID, cfg.Tencent.SecretKey, region)
	if err != nil {
		return nil, fmt.Errorf("mail: tencent client: %w", err)
	}
	return &tencentSender{
		api:  client,
		from: firstNonEmpty(cfg.From, cfg.Tencent.FromEmail),
	}, nil
}

func (s *tencentSender) Send(ctx context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	from := firstNonEmpty(msg.From, s.from)
	if from == "" {
		return errors.New("mail: tencent from_email or from is required")
	}

	req := &tencentSes.SendEmailRequest{
		FromEmailAddress: new(from),
		Subject:          new(msg.Subject),
		Destination:      stringPtrs(msg.To),
		Cc:               stringPtrs(msg.Cc),
		Bcc:              stringPtrs(msg.Bcc),
	}
	if msg.ReplyTo != "" {
		req.ReplyToAddresses = new(msg.ReplyTo)
	}
	// Simple is Tencent SES's raw-body path. The Template path is out of scope
	// for the Message interface (mail.md §2).
	if msg.Text != "" || msg.HTML != "" {
		// Tencent SES expects base64-encoded HTML/text in Simple.
		simple := &tencentSes.Simple{}
		if msg.HTML != "" {
			simple.Html = new(base64.StdEncoding.EncodeToString([]byte(msg.HTML)))
		}
		if msg.Text != "" {
			simple.Text = new(base64.StdEncoding.EncodeToString([]byte(msg.Text)))
		}
		req.Simple = simple
	}
	for _, a := range msg.Attachments {
		if a.Inline {
			return errors.New("mail: tencent SES does not support inline attachments; use smtp")
		}
		req.Attachments = append(req.Attachments, &tencentSes.Attachment{
			FileName: new(a.Filename),
			Content:  new(base64.StdEncoding.EncodeToString(a.Data)),
		})
	}
	if h, err := headersJSON(msg.Headers); err != nil {
		return err
	} else if h != "" {
		req.SmtpHeaders = new(h)
	}

	resp, err := s.api.SendEmailWithContext(ctx, req)
	if err != nil {
		return fmt.Errorf("mail: tencent send: %w", err)
	}
	if resp == nil || resp.Response == nil {
		return errors.New("mail: tencent send: empty response")
	}
	return nil
}

func stringPtrs(ss []string) []*string {
	if len(ss) == 0 {
		return nil
	}
	out := make([]*string, len(ss))
	for i := range ss {
		out[i] = new(ss[i])
	}
	return out
}
