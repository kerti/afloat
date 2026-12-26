package email

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The credentials every test uses: obvious fakes, never a real secret.
const (
	fakeUser     = "fake-user"
	fakePassword = "fake-password-0000"
	fakeTo       = "recipient@example.test"
	fakeFrom     = "afloat@example.test"
)

// fakeServer is a scripted SMTP server on 127.0.0.1 that serves one connection
// at a time and records what it was told.
type fakeServer struct {
	host string
	port int
	ln   net.Listener

	// startTLS makes it advertise STARTTLS with tlsCert; auth makes it advertise
	// AUTH PLAIN; authReply, when set, is its answer to AUTH (default 235).
	startTLS  bool
	tlsCert   tls.Certificate
	auth      bool
	authReply string
	// rcptReply, when set, is its answer to RCPT TO (default 250).
	rcptReply string

	mu       sync.Mutex
	commands []string // every command line, AUTH's credentials included
	data     string   // the DATA payload of the last message
	secure   bool     // whether the last message arrived over TLS
	serving  sync.WaitGroup

	// stallAt makes it go silent at one step: "greeting", a command's verb,
	// "handshake" (STARTTLS accepted, then nothing), "body" (354, then it stops
	// reading) or "reply" (the message read, never answered).
	stallAt string
	// delay is waited before every reply.
	delay time.Duration
	// pause is waited after every 64 KiB of a message read: a slow link.
	pause time.Duration
	// quit ends the stalls when the test is over.
	quit chan struct{}
}

// stall waits for the test to end when the server is to go silent at step.
func (s *fakeServer) stall(step string) bool {
	if s.stallAt != step {
		return false
	}
	<-s.quit
	return true
}

func newFakeServer(t *testing.T, configure func(*fakeServer)) *fakeServer {
	t.Helper()
	s := &fakeServer{quit: make(chan struct{})}
	if configure != nil {
		configure(s)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		close(s.quit)
		_ = ln.Close()
	})
	s.ln = ln
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	s.host = host
	s.port, _ = strconv.Atoi(portStr)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// A small receive buffer, so that a server that reads slowly, or
			// not at all, is soon felt by the sender, as a slow link is.
			if tc, ok := conn.(*net.TCPConn); ok && (s.pause > 0 || s.stallAt == "body") {
				_ = tc.SetReadBuffer(64 << 10)
			}
			s.serving.Add(1)
			go func() {
				defer s.serving.Done()
				s.serve(conn)
			}()
		}
	}()
	return s
}

func (s *fakeServer) close() { _ = s.ln.Close() }

// waitIdle waits for every connection served to have ended.
func (s *fakeServer) waitIdle() { s.serving.Wait() }

func (s *fakeServer) record(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, line)
}

func (s *fakeServer) sawCommand(prefix string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.commands {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (s *fakeServer) received() (data string, secure bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data, s.secure
}

func (s *fakeServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	secure := false
	r := bufio.NewReader(conn)
	say := func(format string, args ...any) {
		time.Sleep(s.delay)
		_, _ = fmt.Fprintf(conn, format+"\r\n", args...)
	}
	if s.stall("greeting") {
		return
	}
	say("220 fake.example.test ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.record(line)
		verb := strings.ToUpper(strings.Fields(line + " x")[0])
		if s.stall(verb) {
			return
		}
		switch verb {
		case "EHLO":
			say("250-fake.example.test")
			if s.startTLS && !secure {
				say("250-STARTTLS")
			}
			if s.auth {
				say("250-AUTH PLAIN")
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go ahead")
			if s.stall("handshake") {
				return
			}
			tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.tlsCert}})
			if err := tc.Handshake(); err != nil {
				return
			}
			conn, secure = tc, true
			r = bufio.NewReader(tc)
			say = func(format string, args ...any) {
				time.Sleep(s.delay)
				_, _ = fmt.Fprintf(tc, format+"\r\n", args...)
			}
		case "AUTH":
			if s.authReply != "" {
				say("%s", s.authReply)
				continue
			}
			say("235 2.7.0 accepted")
		case "MAIL", "RSET":
			say("250 ok")
		case "RCPT":
			if s.rcptReply != "" {
				say("%s", s.rcptReply)
				continue
			}
			say("250 ok")
		case "DATA":
			say("354 end with .")
			if s.stall("body") {
				return
			}
			var b strings.Builder
			unpaused := 0
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
				if unpaused += len(l); unpaused >= 64<<10 {
					unpaused = 0
					time.Sleep(s.pause)
				}
			}
			if s.stall("reply") {
				return
			}
			s.mu.Lock()
			s.data, s.secure = b.String(), secure
			s.mu.Unlock()
			say("250 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

// selfSignedFor makes a certificate for 127.0.0.1 and the pool that trusts it.
func selfSignedFor(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	return selfSigned(t, []net.IP{net.ParseIP("127.0.0.1")}, nil)
}

// selfSigned is a certificate for exactly these names, and a pool that trusts it.
func selfSigned(t *testing.T, ips []net.IP, dnsNames []string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fake.example.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  ips,
		DNSNames:     dnsNames,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func plainAuthPayload(user, password string) string {
	return base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + password))
}
