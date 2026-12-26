package email

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// A send fails when nothing has moved for the idle limit, or when the whole has
// taken the overall one. The limits here are short ones put in place of 30 s and
// 5 min.

const testIdle = 300 * time.Millisecond

func bigMessage(n int) Message {
	msg := hello
	msg.Attachments = []Attachment{{Filename: "a.age", Content: bytes.NewReader(make([]byte, n))}}
	return msg
}

// timedSend is a Send with these limits, and how long it took.
func timedSend(ctx context.Context, t *testing.T, m *SMTPMailer, msg Message, idle, overall time.Duration) (time.Duration, error) {
	t.Helper()
	m.idle, m.overall = idle, overall
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- m.Send(ctx, msg) }()
	select {
	case err := <-done:
		return time.Since(start), err
	case <-time.After(30 * time.Second):
		t.Fatal("the send never ended")
		return 0, nil
	}
}

func TestASilentRelayTimesOutOnTheIdleLimitAtEveryStep(t *testing.T) {
	cert, pool := selfSignedFor(t)
	for _, secure := range []bool{false, true} {
		steps := []string{"greeting", "EHLO", "AUTH", "MAIL", "RCPT", "DATA", "body", "reply"}
		if secure {
			steps = []string{"STARTTLS", "handshake", "AUTH", "MAIL", "RCPT", "DATA", "body", "reply"}
		}
		for _, step := range steps {
			name := step
			if secure {
				name += " over STARTTLS"
			}
			t.Run(name, func(t *testing.T) {
				s := newFakeServer(t, func(s *fakeServer) {
					s.stallAt, s.auth, s.startTLS, s.tlsCert = step, true, secure, cert
				})
				m := testMailer(t, s, func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword })
				m.rootCAs = pool
				msg := hello
				if step == "body" {
					msg = bigMessage(8 << 20)
				}
				took, err := timedSend(context.Background(), t, m, msg, testIdle, 20*time.Second)
				if CodeOf(err) != CodeTimeout {
					t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeTimeout)
				}
				if took < testIdle || took > 10*testIdle {
					t.Errorf("took %s, want about %s", took, testIdle)
				}
			})
		}
	}
}

// A relay that takes a message slowly, or answers each step slowly, is not
// given up on while bytes move: the whole may take far longer than the idle
// limit.
func TestASlowButMovingRelayOutlastsTheIdleLimit(t *testing.T) {
	cert, pool := selfSignedFor(t)
	for name, secure := range map[string]bool{"in the clear": false, "over STARTTLS": true} {
		t.Run("a slow upload "+name, func(t *testing.T) {
			s := newFakeServer(t, func(s *fakeServer) {
				s.pause, s.startTLS, s.tlsCert = 40*time.Millisecond, secure, cert
			})
			m := testMailer(t, s, nil)
			m.rootCAs = pool
			const idle = time.Second
			took, err := timedSend(context.Background(), t, m, bigMessage(4<<20), idle, 30*time.Second)
			if err != nil {
				t.Fatalf("Send after %s: %v", took, err)
			}
			if took < 2*idle {
				t.Fatalf("took %s: not long enough to say anything about a %s idle limit", took, idle)
			}
			s.waitIdle()
			if data, over := s.received(); over != secure || !strings.Contains(data, "a.age") {
				t.Errorf("received %d bytes, over TLS %v", len(data), over)
			}
		})
	}
	t.Run("slow replies", func(t *testing.T) {
		s := newFakeServer(t, func(s *fakeServer) { s.delay = 200 * time.Millisecond })
		const idle = 600 * time.Millisecond
		took, err := timedSend(context.Background(), t, testMailer(t, s, nil), hello, idle, 30*time.Second)
		if err != nil || took < 2*idle {
			t.Errorf("Send = %v after %s, want success past %s", err, took, 2*idle)
		}
	})
}

func TestASendThatIsStillMovingEndsAtTheOverallLimit(t *testing.T) {
	const limit = 1500 * time.Millisecond
	slow := func(s *fakeServer) { s.pause = 60 * time.Millisecond }
	for name, c := range map[string]struct {
		overall  time.Duration
		deadline time.Duration // the context's own, 0 for none
	}{
		"the mailer's own":           {overall: limit},
		"the context's, when sooner": {overall: time.Minute, deadline: limit},
		"the mailer's, when sooner":  {overall: limit, deadline: time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			s := newFakeServer(t, slow)
			ctx := context.Background()
			if c.deadline > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, c.deadline)
				defer cancel()
			}
			took, err := timedSend(ctx, t, testMailer(t, s, nil), bigMessage(8<<20), time.Second, c.overall)
			if CodeOf(err) != CodeTimeout {
				t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeTimeout)
			}
			if took < limit-200*time.Millisecond || took > 3*limit {
				t.Errorf("took %s, want about %s", took, limit)
			}
		})
	}
}

func TestCancellingEndsASendPartWayThroughAMessage(t *testing.T) {
	cert, pool := selfSignedFor(t)
	for name, secure := range map[string]bool{"in the clear": false, "over STARTTLS": true} {
		t.Run(name, func(t *testing.T) {
			s := newFakeServer(t, func(s *fakeServer) { s.stallAt, s.startTLS, s.tlsCert = "body", secure, cert })
			m := testMailer(t, s, nil)
			m.rootCAs = pool
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(500*time.Millisecond, cancel)
			took, err := timedSend(ctx, t, m, bigMessage(8<<20), time.Minute, time.Minute)
			if CodeOf(err) != CodeCanceled {
				t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeCanceled)
			}
			if took > 5*time.Second {
				t.Errorf("took %s, want it ended at the cancel", took)
			}
		})
	}
}

// ---- the connection itself ----

// pipe is a progressConn over an in-memory connection, and its other end.
func pipe(t *testing.T, idle time.Duration) (*progressConn, net.Conn) {
	t.Helper()
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	return &progressConn{Conn: near, idle: idle, limit: time.Now().Add(20 * time.Second)}, far
}

// readSlowly takes n bytes, a few at a time.
func readSlowly(r io.Reader, n int, pause time.Duration) {
	buf := make([]byte, 64)
	for n > 0 {
		got, err := r.Read(buf[:min(len(buf), n)])
		if err != nil {
			return
		}
		n -= got
		time.Sleep(pause)
	}
}

func TestOneLargeWriteGoesOnWhileItsBytesMove(t *testing.T) {
	c, far := pipe(t, testIdle)
	const size = 64 * 40
	go readSlowly(far, size, 25*time.Millisecond)
	start := time.Now()
	n, err := c.Write(make([]byte, size))
	if err != nil || n != size {
		t.Fatalf("Write = %d, %v after %s", n, err, time.Since(start))
	}
	if took := time.Since(start); took < 2*testIdle {
		t.Fatalf("took %s: too quick to say anything about %s", took, testIdle)
	}
}

func TestAWriteThatStopsMovingTimesOutAndSoDoesWhatFollows(t *testing.T) {
	c, far := pipe(t, testIdle)
	go readSlowly(far, 128, 10*time.Millisecond) // then nothing more
	start := time.Now()
	n, err := c.Write(make([]byte, 4096))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || n != 128 {
		t.Fatalf("Write = %d, %v; want 128 bytes and a timeout", n, err)
	}
	if took := time.Since(start); took < testIdle || took > 4*testIdle {
		t.Errorf("took %s, want about %s after the last byte moved", took, testIdle)
	}
	// net/smtp ignores the error of the flush that ends DATA and then reads the
	// reply: the read must not wait the idle limit all over again.
	start = time.Now()
	if _, err := c.Read(make([]byte, 1)); !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("Read = %v, want a timeout", err)
	}
	if took := time.Since(start); took > testIdle/2 {
		t.Errorf("the read after it waited %s", took)
	}
}

// crypto/tls sets a short write deadline of its own to send its closing alert.
func TestADeadlineSetByTheCallerIsStillHonoured(t *testing.T) {
	c, _ := pipe(t, 10*time.Second)
	if err := c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Write([]byte("x")); err == nil {
		t.Fatal("want a timeout")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s, want the caller's 100ms", took)
	}
}

type bufferSpy struct {
	net.Conn
	set *int
}

func (b bufferSpy) SetWriteBuffer(n int) error {
	*b.set = n
	return nil
}

// Progress is counted as the kernel takes bytes, so what it may hold unsent is
// bounded: an autotuned buffer of some megabytes would still be draining, in
// silence, long after the last write on a slow link.
func TestASendBoundsWhatTheKernelHoldsUnsent(t *testing.T) {
	s := newFakeServer(t, nil)
	m := testMailer(t, s, nil)
	set, dial := 0, m.dial
	m.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		return bufferSpy{Conn: conn, set: &set}, err
	}
	if err := m.Send(context.Background(), hello); err != nil {
		t.Fatal(err)
	}
	if set != sendBuffer {
		t.Errorf("send buffer set to %d, want %d", set, sendBuffer)
	}
}
