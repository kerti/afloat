package email

import (
	"errors"
	"net"
	"sync"
	"time"
)

// A send has two limits: how long it may go with no byte moving, and how long it
// may take in all. One deadline for the whole cannot serve both a relay that has
// gone silent, to be given up on soon, and a large attachment on a slow link,
// which is moving and should be let finish.

const (
	// SendIdleTimeout is how long a send may go without a byte written or read
	// before it is given up, at any step from the dial to the relay's final
	// reply.
	SendIdleTimeout = 30 * time.Second
	// SendTimeout is the most a whole send may take however well it is moving.
	SendTimeout = 5 * time.Minute
)

// sendBuffer bounds what the kernel holds of a message and has not yet sent. A
// write counts as progress when the kernel takes the bytes, so after the last
// one the wait for the relay's reply is silent while the buffer drains, and an
// unbounded buffer (some megabytes) would take longer than the idle limit on a
// slow link. 128 KiB drains within it above about 100 kbit/s. The price is a
// ceiling on speed of one buffer per round trip.
const sendBuffer = 128 << 10

// progressConn is a connection that times out when it stops moving. Every Read
// and Write gets a deadline of its own, renewed while bytes move and never past
// limit. crypto/tls wraps it after STARTTLS, so the rule holds there too.
//
// Once a Read or Write has timed out, every later one fails at once: net/smtp
// drops the error of the flush that ends DATA and goes on to read the reply,
// which must not wait the idle limit a second time.
type progressConn struct {
	net.Conn
	idle  time.Duration
	limit time.Time

	mu sync.Mutex
	// readBy and writeBy are deadlines a caller set, which still bind (crypto/tls
	// sets one to send its closing alert); zero when none.
	readBy, writeBy time.Time
	dead            error
}

func (c *progressConn) Read(p []byte) (int, error) {
	readBy, _, dead := c.state()
	if dead != nil {
		return 0, dead
	}
	// A read returns as soon as anything arrives, so one deadline is one wait
	// without progress.
	if err := c.Conn.SetReadDeadline(earliest(time.Now().Add(c.idle), c.limit, readBy)); err != nil {
		return 0, err
	}
	n, err := c.Conn.Read(p)
	c.giveUpOn(err)
	return n, err
}

// Write returns only when the whole of p is written, so a large one on a slow
// link would outlast any single deadline that also caught a silent relay. It is
// given short deadlines instead, and goes on while each leaves it further along
// than the idle limit ago.
func (c *progressConn) Write(p []byte) (int, error) {
	_, writeBy, dead := c.state()
	if dead != nil {
		return 0, dead
	}
	written := 0
	moved := time.Now()
	for {
		until := earliest(moved.Add(c.idle), c.limit, writeBy)
		if err := c.Conn.SetWriteDeadline(earliest(time.Now().Add(c.idle/10), until)); err != nil {
			return written, err
		}
		n, err := c.Conn.Write(p[written:])
		written += n
		if n > 0 {
			moved = time.Now()
		}
		if err == nil {
			if written == len(p) {
				return written, nil
			}
			continue
		}
		_, writeBy, _ = c.state()
		if isTimeout(err) && time.Now().Before(earliest(moved.Add(c.idle), c.limit, writeBy)) {
			continue
		}
		c.giveUpOn(err)
		return written, err
	}
}

func (c *progressConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readBy, c.writeBy = t, t
	c.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

func (c *progressConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readBy = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *progressConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeBy = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *progressConn) state() (readBy, writeBy time.Time, dead error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readBy, c.writeBy, c.dead
}

func (c *progressConn) giveUpOn(err error) {
	if !isTimeout(err) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dead = err
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// earliest is the soonest of the times that are set.
func earliest(t time.Time, others ...time.Time) time.Time {
	for _, o := range others {
		if !o.IsZero() && (t.IsZero() || o.Before(t)) {
			t = o
		}
	}
	return t
}
