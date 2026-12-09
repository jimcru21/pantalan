package publicip_test

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/publicip"
)

func TestTheOverrideIsThePublicIP(t *testing.T) {
	if got := publicip.New(publicip.Deps{Override: "203.0.113.10"}).IP(); got != "203.0.113.10" {
		t.Errorf("IP() = %q, want the override 203.0.113.10", got)
	}
}

// addrs fakes the Node's interface addresses, each in CIDR form.
func addrs(cidrs ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		var out []net.Addr
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				panic(err)
			}
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
}

func TestTheFirstPublicInterfaceIPv4IsThePublicIP(t *testing.T) {
	r := publicip.New(publicip.Deps{InterfaceAddrs: addrs("203.0.113.10/24", "198.51.100.7/24")})
	if got := r.IP(); got != "203.0.113.10" {
		t.Errorf("IP() = %q, want the first public IPv4 203.0.113.10", got)
	}
}

func TestTheOverrideBeatsTheInterfaces(t *testing.T) {
	r := publicip.New(publicip.Deps{Override: "192.0.2.1", InterfaceAddrs: addrs("203.0.113.10/24")})
	if got := r.IP(); got != "192.0.2.1" {
		t.Errorf("IP() = %q, want the override 192.0.2.1", got)
	}
}

func TestAddressesJustOutsideTheSkippedRangesArePublic(t *testing.T) {
	for _, ip := range []string{"172.32.0.1", "172.15.255.254", "100.128.0.1", "100.63.255.254", "11.0.0.1", "192.169.0.1"} {
		if got := publicip.New(publicip.Deps{InterfaceAddrs: addrs(ip + "/24")}).IP(); got != ip {
			t.Errorf("IP() = %q, want %s", got, ip)
		}
	}
}

func TestNonPublicInterfaceAddressesAreSkipped(t *testing.T) {
	for _, skipped := range []string{
		"10.0.0.5/8",          // private
		"172.16.4.2/12",       // private
		"172.31.255.1/12",     // private, top of 172.16/12
		"192.168.1.20/24",     // private
		"100.64.0.1/10",       // CGNAT
		"100.127.255.254/10",  // CGNAT, top of 100.64/10
		"127.0.0.1/8",         // loopback
		"169.254.10.1/16",     // link-local
		"2001:db8::1/64",      // IPv6
		"2606:4700::1111/128", // IPv6, global
		"fe80::1/64",          // IPv6 link-local
	} {
		t.Run(skipped, func(t *testing.T) {
			if got := publicip.New(publicip.Deps{InterfaceAddrs: addrs(skipped)}).IP(); got != "" {
				t.Errorf("IP() = %q, want \"\" (unknown): %s doesn't count", got, skipped)
			}
			r := publicip.New(publicip.Deps{InterfaceAddrs: addrs(skipped, "203.0.113.10/24")})
			if got := r.IP(); got != "203.0.113.10" {
				t.Errorf("IP() = %q, want 203.0.113.10, the first public IPv4 after %s", got, skipped)
			}
		})
	}
}

func TestWithNoOverrideThePublicIPIsUnknown(t *testing.T) {
	if got := publicip.New(publicip.Deps{InterfaceAddrs: addrs()}).IP(); got != "" {
		t.Errorf("IP() = %q, want \"\" (unknown)", got)
	}
}

// whatsMyIP stands in for the outside service: it answers each lookup
// with the next of answers (the last one repeats) and counts lookups.
type whatsMyIP struct {
	srv     *httptest.Server
	lookups atomic.Int32
}

func newWhatsMyIP(t *testing.T, answers ...string) *whatsMyIP {
	w := &whatsMyIP{}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		n := int(w.lookups.Add(1))
		fmt.Fprint(rw, answers[min(n, len(answers))-1])
	}))
	t.Cleanup(w.srv.Close)
	return w
}

// clock is a fake clock the test moves forward.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func resolver(w *whatsMyIP, c *clock, ifaces func() ([]net.Addr, error)) *publicip.Resolver {
	return publicip.New(publicip.Deps{InterfaceAddrs: ifaces, WhatsMyIPURL: w.srv.URL, Client: w.srv.Client(), Now: c.Now})
}

// eventually asks IP() until it returns want, as a lookup runs in the
// background.
func eventually(t *testing.T, r *publicip.Resolver, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for got := r.IP(); got != want; got = r.IP() {
		if time.Now().After(deadline) {
			t.Fatalf("IP() = %q, want %q", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTheOutsideServiceIsAskedOnlyWithoutAPublicInterfaceIPv4(t *testing.T) {
	w := newWhatsMyIP(t, "198.51.100.7")
	c := &clock{}
	r := resolver(w, c, addrs("10.0.0.5/8"))
	if got := r.IP(); got != "" {
		t.Errorf("first IP() = %q, want \"\" (unknown) while the lookup runs", got)
	}
	eventually(t, r, "198.51.100.7")

	for _, r := range []*publicip.Resolver{
		resolver(w, c, addrs("203.0.113.10/24")),
		publicip.New(publicip.Deps{Override: "192.0.2.1", WhatsMyIPURL: w.srv.URL, Client: w.srv.Client(), Now: c.Now}),
	} {
		r.IP()
	}
	time.Sleep(20 * time.Millisecond)
	if n := w.lookups.Load(); n != 1 {
		t.Errorf("lookups = %d, want 1: the override and a public interface IPv4 never ask", n)
	}
}

// waitForLookups waits until the outside service has been asked n times,
// then a little longer for the resolver to keep the answer.
func waitForLookups(t *testing.T, w *whatsMyIP, n int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for w.lookups.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("lookups = %d, want %d", w.lookups.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
}

func TestAnOutsideAnswerThatIsntAnIPv4IsAFailure(t *testing.T) {
	for _, bad := range []string{"not an ip", "2001:db8::1", "::ffff:198.51.100.7", "198.51.100", "<html>198.51.100.7</html>"} {
		t.Run(bad, func(t *testing.T) {
			w := newWhatsMyIP(t, bad, "198.51.100.7")
			c := &clock{}
			r := resolver(w, c, addrs())
			r.IP()
			waitForLookups(t, w, 1)
			if got := r.IP(); got != "" {
				t.Errorf("IP() = %q, want \"\" (unknown): %q isn't an IPv4", got, bad)
			}
			c.advance(time.Minute)
			eventually(t, r, "198.51.100.7")
		})
	}
}

func TestASuccessIsKeptForAnHour(t *testing.T) {
	w := newWhatsMyIP(t, "198.51.100.7", "203.0.113.10")
	c := &clock{}
	r := resolver(w, c, addrs())
	eventually(t, r, "198.51.100.7")

	c.advance(time.Hour - time.Second)
	if got := r.IP(); got != "198.51.100.7" {
		t.Errorf("IP() just under an hour later = %q, want 198.51.100.7", got)
	}
	time.Sleep(20 * time.Millisecond)
	if n := w.lookups.Load(); n != 1 {
		t.Errorf("lookups just under an hour later = %d, want 1", n)
	}

	c.advance(time.Second)
	eventually(t, r, "203.0.113.10")
}

func TestAFailureIsKeptForAMinute(t *testing.T) {
	w := newWhatsMyIP(t, "nope", "198.51.100.7")
	c := &clock{}
	r := resolver(w, c, addrs())
	r.IP()
	waitForLookups(t, w, 1)

	c.advance(time.Minute - time.Second)
	if got := r.IP(); got != "" {
		t.Errorf("IP() just under a minute after a failure = %q, want \"\" (unknown)", got)
	}
	time.Sleep(20 * time.Millisecond)
	if n := w.lookups.Load(); n != 1 {
		t.Errorf("lookups just under a minute after a failure = %d, want 1", n)
	}

	c.advance(time.Second)
	eventually(t, r, "198.51.100.7")
}

func TestWithNoClientTheLookupStillRuns(t *testing.T) {
	w := newWhatsMyIP(t, "198.51.100.7")
	r := publicip.New(publicip.Deps{InterfaceAddrs: addrs(), WhatsMyIPURL: w.srv.URL, Now: (&clock{}).Now})
	eventually(t, r, "198.51.100.7")
}

func TestAskingNeverWaitsForALookupAndOnlyOneRunsAtATime(t *testing.T) {
	var lookups atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		<-release
		fmt.Fprint(rw, "198.51.100.7")
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	r := publicip.New(publicip.Deps{InterfaceAddrs: addrs(), WhatsMyIPURL: srv.URL, Client: srv.Client(), Now: (&clock{}).Now})

	for i := range 10 {
		start := time.Now()
		if got := r.IP(); got != "" {
			t.Fatalf("IP() #%d = %q, want \"\" (unknown) while the lookup runs", i+1, got)
		}
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("IP() #%d took %v, want it straight away", i+1, d)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := lookups.Load(); n != 1 {
		t.Errorf("lookups while one runs = %d, want 1", n)
	}

	close(release)
	eventually(t, r, "198.51.100.7")
}
