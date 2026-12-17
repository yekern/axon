// Package mail provides a unified Mailer interface with pluggable drivers:
// smtp via go-mail, vendor APIs (aliyun/tencent/sendcloud) and log for local
// development — mail.md.
package mail

import (
	"errors"
	"fmt"
	"strings"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/mail/driver"
)

// Mailer sends one email message synchronously. Batch/marketing sending is
// meant to go through the queue; the interface itself does not embed a queue.
type Mailer = driver.Mailer

// Message is the driver-agnostic email input.
type Message = driver.Message

// Attachment is one file attached to a message.
type Attachment = driver.Attachment

// Driver constructs a Mailer from the mail config.
type Driver = driver.Driver

func mergeDrivers(builtin, custom []Driver) []Driver {
	if len(custom) == 0 {
		return builtin
	}
	byName := make(map[string]Driver, len(builtin)+len(custom))
	for _, d := range builtin {
		byName[canonicalDriverName(d.Name())] = d
	}
	for _, d := range custom {
		byName[canonicalDriverName(d.Name())] = d
	}
	out := make([]Driver, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	return out
}

// New builds the mailer for the configured driver. Extra drivers extend or
// override the built-ins.
func New(cfg *config.MailConfig, drivers ...Driver) (Mailer, error) {
	if cfg == nil {
		return nil, errors.New("mail: config is required")
	}
	name := normalizeDriver(cfg.Driver)
	for _, d := range mergeDrivers(defaultDrivers(), drivers) {
		if canonicalDriverName(d.Name()) == name {
			return d.Open(cfg)
		}
	}
	return nil, fmt.Errorf("mail: unsupported driver %q", cfg.Driver)
}

// CheckProduction rejects the log driver in production so a misconfigured
// deployment never silently drops outgoing mail.
func CheckProduction(cfg *config.MailConfig, env string) error {
	if cfg == nil || env != "production" {
		return nil
	}
	if normalizeDriver(cfg.Driver) == "log" {
		return errors.New("mail: driver \"log\" is not allowed in production")
	}
	return nil
}

func normalizeDriver(s string) string {
	s = canonicalDriverName(s)
	if s == "" {
		return "log"
	}
	return s
}

func canonicalDriverName(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
