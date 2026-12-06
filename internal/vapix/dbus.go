package vapix

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

// ServiceAccount fetches local VAPIX credentials from AXIS OS over the system
// D-Bus (com.axis.HTTPConf1.VAPIXServiceAccounts1.GetCredentials). They are
// held in memory only and re-fetched after a 401 or a restart.
type ServiceAccount struct {
	Account string

	mu         sync.Mutex
	user, pass string
}

// Get implements Credentials.
func (s *ServiceAccount) Get(ctx context.Context) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.user != "" {
		return s.user, s.pass, nil
	}
	conn, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	var cred string
	obj := conn.Object("com.axis.HTTPConf1", "/com/axis/HTTPConf1/VAPIXServiceAccounts1")
	if err := obj.CallWithContext(ctx, "com.axis.HTTPConf1.VAPIXServiceAccounts1.GetCredentials", 0, s.Account).Store(&cred); err != nil {
		return "", "", err
	}
	user, pass, ok := strings.Cut(cred, ":")
	if !ok || user == "" || pass == "" {
		return "", "", errors.New("unexpected credential format from GetCredentials")
	}
	s.user, s.pass = user, pass
	return user, pass, nil
}

// Invalidate implements Credentials.
func (s *ServiceAccount) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.user, s.pass = "", ""
}
