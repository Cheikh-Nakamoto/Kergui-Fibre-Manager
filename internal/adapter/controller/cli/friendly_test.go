package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// A new box demanding a new password (#92): the PC sends the household to
// the app, in French, and offers no flow of its own.
func TestFriendly_PasswordChangeRequired(t *testing.T) {
	msg := friendly(fmt.Errorf("login: %w", domain.ErrPasswordChangeRequired))
	for _, want := range []string{"nouveau mot de passe", "application Kergui"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}

// A box behind its self-signed certificate is there: the CLI says which flag
// to pass, not to check the LAN.
func TestFriendly_SelfSignedRouter(t *testing.T) {
	msg := friendly(fmt.Errorf("%w: router unreachable: Get \"https://192.168.1.1/\": tls: failed to verify certificate: x509: certificate relies on legacy Common Name field", domain.ErrRouterUnreachable))
	if !strings.Contains(msg, "--router-insecure") || strings.Contains(msg, "LAN connection") {
		t.Errorf("message %q should point at --router-insecure, not the LAN", msg)
	}
	if msg := friendly(fmt.Errorf("%w: dial tcp: i/o timeout", domain.ErrRouterUnreachable)); !strings.Contains(msg, "LAN connection") {
		t.Errorf("a box that does not answer still says to check the LAN: %q", msg)
	}
}
