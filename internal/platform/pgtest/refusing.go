// Package pgtest is a postgres that refuses every login, for tests that need no docker.
package pgtest

import (
	"net"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

// Refusing speaks postgres' own protocol up to the login and then answers with one error, as a
// server does that holds another password.
type Refusing struct {
	// URL is where it listens, as platform.PgConnect takes it.
	URL string
	// Logins is how many logins it refused.
	Logins atomic.Int32
}

// NewRefusing starts one that answers each login with the SQLSTATE code and message(password),
// password being the one it was sent. It stops with the test.
func NewRefusing(t *testing.T, code string, message func(password string) string) *Refusing {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &Refusing{URL: "jdbc:postgresql://" + listener.Addr().String() + "/postgres"}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.refuse(conn, code, message)
		}
	}()
	return server
}

func (r *Refusing) refuse(conn net.Conn, code string, message func(string) string) {
	defer conn.Close()
	backend := pgproto3.NewBackend(conn, conn)
	for {
		start, err := backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
		if _, asksTLS := start.(*pgproto3.SSLRequest); asksTLS {
			// No TLS here. The client then tries again without it, on this connection or a new one.
			if _, err := conn.Write([]byte("N")); err != nil {
				return
			}
			continue
		}
		break
	}
	backend.Send(&pgproto3.AuthenticationCleartextPassword{})
	if backend.Flush() != nil || backend.SetAuthType(pgproto3.AuthTypeCleartextPassword) != nil {
		return
	}
	answer, err := backend.Receive()
	if err != nil {
		return
	}
	password, ok := answer.(*pgproto3.PasswordMessage)
	if !ok {
		return
	}
	r.Logins.Add(1)
	backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: code, Message: message(password.Password)})
	_ = backend.Flush()
}
