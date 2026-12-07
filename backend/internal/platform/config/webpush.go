package config

import (
	"errors"
	"strings"
)

// WebPush is the VAPID identity for browser notifications. The settings are
// all unset (push is off) or all set.
type WebPush struct {
	PublicKey  string // WEB_PUSH_VAPID_PUBLIC_KEY
	PrivateKey Secret // WEB_PUSH_VAPID_PRIVATE_KEY
	Subject    string // WEB_PUSH_SUBJECT: mailto: or https: contact for push services
}

// Enabled reports whether web push is configured.
func (w WebPush) Enabled() bool { return w.PublicKey != "" }

func webPushSettings(getenv func(string) string, problems *[]error) WebPush {
	public, private, subject := getenv("WEB_PUSH_VAPID_PUBLIC_KEY"), getenv("WEB_PUSH_VAPID_PRIVATE_KEY"), getenv("WEB_PUSH_SUBJECT")
	if public == "" && private == "" && subject == "" {
		return WebPush{}
	}
	if public == "" || private == "" {
		*problems = append(*problems, errors.New("WEB_PUSH_VAPID_PUBLIC_KEY and WEB_PUSH_VAPID_PRIVATE_KEY: both required when any web push setting is set"))
	}
	if !strings.HasPrefix(subject, "mailto:") && !strings.HasPrefix(subject, "https:") {
		*problems = append(*problems, errors.New("WEB_PUSH_SUBJECT: required when any web push setting is set, a mailto: or https: contact"))
	}
	return WebPush{PublicKey: public, PrivateKey: Secret{value: []byte(private)}, Subject: subject}
}
