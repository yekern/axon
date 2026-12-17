// Package sms provides a unified SMS Sender interface with pluggable drivers.
// log is built in for local development; aliyun/tencent/huawei drivers are
// optional driver packages; custom vendors are injected via
// bootstrap.Options.SmsDrivers — sms.md.
package sms

import (
	"errors"
	"fmt"
	"strings"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/sms/driver"
	"github.com/yekern/axon/sms/internal/smsutil"
)

var errNoPhones = smsutil.ErrNoPhones

// SendRequest is the driver-agnostic send input.
type SendRequest = driver.SendRequest

// SendFailure records one recipient that failed at the vendor.
type SendFailure = driver.SendFailure

// SendResult summarizes a send.
type SendResult = driver.SendResult

// PartialError is returned when some recipients succeeded and some failed.
type PartialError = driver.PartialError

// AllFailedError is returned when every recipient failed.
type AllFailedError = driver.AllFailedError

// Sender is the SMS sending contract.
type Sender = driver.Sender

// Driver constructs a Sender from the SMS config.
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

// New builds the sender for the configured driver. Extra drivers extend or
// override the built-ins.
func New(cfg *config.SmsConfig, drivers ...Driver) (Sender, error) {
	if cfg == nil {
		return nil, errors.New("sms: config is required")
	}
	name := normalizeDriver(cfg.Driver)
	for _, d := range mergeDrivers(defaultDrivers(), drivers) {
		if canonicalDriverName(d.Name()) == name {
			return d.Open(cfg)
		}
	}
	return nil, fmt.Errorf("sms: unsupported driver %q", cfg.Driver)
}

// CheckProduction rejects the log driver in production.
func CheckProduction(cfg *config.SmsConfig, env string) error {
	if cfg == nil || env != "production" {
		return nil
	}
	if normalizeDriver(cfg.Driver) == "log" {
		return errors.New("sms: driver \"log\" is not allowed in production")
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
