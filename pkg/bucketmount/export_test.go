package bucketmount

import "time"

// SetRetry shortens how long a failing request is repeated.
func (c *Client) SetRetry(d time.Duration) { c.retry = d }

// SetStall shortens how long an answer may bring nothing.
func (c *Client) SetStall(d time.Duration) { c.stall = d }

// Held is how many bytes open files hold now.
func (m *Memory) Held() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return readMemory - m.free
}

// ReadMemory is the most they may hold.
const ReadMemory = readMemory
