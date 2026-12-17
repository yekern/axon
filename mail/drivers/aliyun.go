//go:build (!axon_core && !axon_no_mail_aliyun) || axon_mail_aliyun

package drivers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	openapiutil "github.com/alibabacloud-go/darabonba-openapi/v2/utils"
	aliyunDm "github.com/alibabacloud-go/dm-20151123/v2/client"
	"github.com/alibabacloud-go/tea/dara"

	"github.com/yekern/axon/config"
)

// aliyunMailAPI is the narrow SDK surface the aliyun sender uses;
// *aliyunDm.Client satisfies it and tests inject a fake.
type aliyunMailAPI interface {
	SingleSendMailWithContext(ctx context.Context, req *aliyunDm.SingleSendMailRequest, runtime *dara.RuntimeOptions) (*aliyunDm.SingleSendMailResponse, error)
}

type aliyunSender struct {
	api         aliyunMailAPI
	accountName string
	from        string
}

// aliyunDriver registers the Aliyun DirectMail vendor.
type aliyunDriver struct{}

func (aliyunDriver) Name() string { return "aliyun" }

func (aliyunDriver) Open(cfg *config.MailConfig) (Mailer, error) {
	if cfg == nil || cfg.Aliyun.AccessKeyID == "" || cfg.Aliyun.AccessSecret == "" {
		return nil, errors.New("mail: aliyun access_key_id and access_secret are required")
	}
	endpoint := cfg.Aliyun.Endpoint
	if endpoint == "" {
		endpoint = "dm.aliyuncs.com"
	}
	oc := &openapiutil.Config{}
	oc.SetAccessKeyId(cfg.Aliyun.AccessKeyID)
	oc.SetAccessKeySecret(cfg.Aliyun.AccessSecret)
	oc.SetEndpoint(endpoint)
	oc.SetConnectTimeout(10000)
	oc.SetReadTimeout(30000)
	client, err := aliyunDm.NewClient(oc)
	if err != nil {
		return nil, fmt.Errorf("mail: aliyun client: %w", err)
	}
	return &aliyunSender{
		api:         client,
		accountName: cfg.Aliyun.AccountName,
		from:        firstNonEmpty(cfg.From, cfg.Aliyun.AccountName),
	}, nil
}

func (s *aliyunSender) Send(ctx context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Aliyun DirectMail's SingleSendMail has no Cc field and only accepts
	// attachment URLs (not inline bytes), so reject unsupported parts instead
	// of silently dropping them.
	if len(msg.Cc) > 0 {
		return errors.New("mail: aliyun DirectMail does not support cc; use smtp")
	}
	if len(msg.Attachments) > 0 {
		return errors.New("mail: aliyun DirectMail does not support attachment data; use smtp")
	}
	from := firstNonEmpty(msg.From, s.from)
	if from == "" {
		return errors.New("mail: aliyun account_name or from is required")
	}
	displayName, addr, err := splitAddress(from)
	if err != nil {
		return fmt.Errorf("mail: aliyun invalid from %q: %w", from, err)
	}
	if len(msg.To) == 0 {
		return errors.New("mail: aliyun requires at least one to recipient")
	}

	req := &aliyunDm.SingleSendMailRequest{
		AccountName:    new(addr),
		AddressType:    new(int32(1)), // sender address
		ReplyToAddress: new(false),    // required by the API; enabled below when ReplyTo is set
		ToAddress:      new(strings.Join(msg.To, ",")),
		Subject:        new(msg.Subject),
		HtmlBody:       optString(msg.HTML),
		TextBody:       optString(msg.Text),
	}
	if displayName != "" {
		req.FromAlias = new(displayName)
	}
	if len(msg.Bcc) > 0 {
		req.BccAddress = new(strings.Join(msg.Bcc, ","))
	}
	if msg.ReplyTo != "" {
		req.ReplyAddress = new(msg.ReplyTo)
		req.ReplyToAddress = new(true)
	}
	if h, err := headersJSON(msg.Headers); err != nil {
		return err
	} else if h != "" {
		req.Headers = new(h)
	}

	resp, err := s.api.SingleSendMailWithContext(ctx, req, &dara.RuntimeOptions{})
	if err != nil {
		return fmt.Errorf("mail: aliyun send: %w", err)
	}
	if resp == nil || resp.Body == nil {
		return errors.New("mail: aliyun send: empty response")
	}
	if resp.StatusCode != nil && *resp.StatusCode != 200 {
		return fmt.Errorf("mail: aliyun send: status %d", *resp.StatusCode)
	}
	return nil
}
