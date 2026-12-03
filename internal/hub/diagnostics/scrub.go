package diagnostics

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
)

// The hub scrubs every report it receives, even though the app scrubs it
// before sending: a report must never carry a password, a device's full MAC
// or a phone number, whichever app version sent it.

// masked replaces a secret's value.
const masked = "***"

// secretName is a key whose value is a secret: password, pwd, pass, token
// or secret, alone or at the end of a longer name (newPassword,
// access_token).
const secretName = `[a-z0-9_]*(?:password|passwd|pwd|pass|token|secret)`

var (
	// password=…, pwd = '…', access_token=…: the value up to a space or
	// a separator, or quoted.
	secretAssignment = regexp.MustCompile(`(?i)\b(` + secretName + `)(\s*=\s*)("[^"]*"|'[^']*'|[^\s&,;"']+)`)
	// "password": "…", in JSON.
	secretJSON = regexp.MustCompile(`(?i)("` + secretName + `"\s*:\s*)"(?:[^"\\]|\\.)*"`)
	// \"password\":\"…\", JSON inside a JSON string (a request body logged
	// as one field of a log line).
	secretEscapedJSON = regexp.MustCompile(`(?i)(\\"` + secretName + `\\"\s*:\s*)\\"(?:[^"\\]|\\[^"])*\\"`)
	// A bearer token, as an Authorization header is logged.
	bearerToken = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]+`)
	// secretKey is a context key whose value is a secret.
	secretKey = regexp.MustCompile(`(?i)^` + secretName + `$`)

	// A MAC address, with colons or with dashes: its first three bytes
	// name the maker, the last three the device.
	macColons = regexp.MustCompile(`\b([0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}):[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}\b`)
	macDashes = regexp.MustCompile(`\b([0-9A-Fa-f]{2}-[0-9A-Fa-f]{2}-[0-9A-Fa-f]{2})-[0-9A-Fa-f]{2}-[0-9A-Fa-f]{2}-[0-9A-Fa-f]{2}\b`)

	// An international number (E.164: a plus and 8 to 15 digits), with the
	// spaces, dots or dashes people write it with.
	phoneE164 = regexp.MustCompile(`\+[1-9](?:[ .-]?[0-9]){7,14}`)
	// A Senegalese number: nine digits, a mobile (70, 75, 76, 77, 78) or a
	// landline (33), with or without 221 or 00221 in front.
	phoneSenegal = regexp.MustCompile(`\b(?:00221[ .-]?|221[ .-]?)?(?:7[05678]|33)(?:[ .-]?[0-9]){7}\b`)
)

// scrub masks what a report must not carry: the secrets' values, the
// device part of the MAC addresses (AA:BB:CC:xx:xx:xx) and the phone
// numbers (+221••••67). A text without any is returned unchanged, and
// scrubbing twice changes nothing more.
func scrub(s string) string {
	if s == "" {
		return s
	}
	s = secretAssignment.ReplaceAllString(s, "${1}${2}"+masked)
	s = secretJSON.ReplaceAllString(s, `${1}"`+masked+`"`)
	s = secretEscapedJSON.ReplaceAllString(s, `${1}\"`+masked+`\"`)
	s = bearerToken.ReplaceAllString(s, "${1}"+masked)
	s = macColons.ReplaceAllStringFunc(s, func(m string) string { return strings.ToUpper(m[:8]) + ":xx:xx:xx" })
	s = macDashes.ReplaceAllStringFunc(s, func(m string) string { return strings.ToUpper(m[:8]) + "-xx-xx-xx" })
	s = phoneE164.ReplaceAllStringFunc(s, maskPhone)
	s = phoneSenegal.ReplaceAllStringFunc(s, maskPhone)
	return s
}

// maskPhone keeps a number's country code and its last two digits, as the
// hub masks a number everywhere else.
func maskPhone(m string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, m)
	digits = strings.TrimPrefix(digits, "00")
	if !strings.HasPrefix(m, "+") && len(digits) == 9 {
		digits = "221" + digits
	}
	return alertsdomain.Phone("+" + digits).Masked()
}

// scrubContext scrubs the app's free context: every text value and every
// key, and the whole value of a secret's key (password, token…). It must be
// a JSON object; it is returned compact.
func scrubContext(raw json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(scrubValue(v)); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func scrubValue(v any) any {
	switch t := v.(type) {
	case string:
		return scrub(cleanText(t))
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			key := scrub(cleanText(k))
			switch val.(type) {
			case string, json.Number:
				if secretKey.MatchString(k) {
					out[key] = masked
					continue
				}
			}
			out[key] = scrubValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = scrubValue(val)
		}
		return out
	default:
		return v
	}
}

// cleanText makes a text storable: valid UTF-8, without the NUL Postgres
// refuses.
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}
