package browser

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// proxyGet asks for a page like the browser does: with CONNECT for https and with
// the full address for http. It returns the status of the proxy and the text.
func proxyGet(t *testing.T, proxy *allowlistProxy, scheme, hostPort string) (int, string) {
	t.Helper()
	own, err := url.Parse(proxy.url)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", own.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: hostPort}, Host: hostPort, Header: http.Header{}}
	if scheme == "http" {
		request = &http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "http", Host: hostPort, Path: "/"}, Header: http.Header{}}
	}
	password, _ := own.User.Password()
	login := &http.Request{Header: http.Header{}}
	login.SetBasicAuth(own.User.Username(), password)
	request.Header.Set("Proxy-Authorization", login.Header.Get("Authorization"))
	if scheme == "http" {
		err = request.WriteProxy(conn)
	} else {
		err = request.Write(conn)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if scheme != "http" && resp.StatusCode == http.StatusOK {
		return resp.StatusCode, "" // the tunnel is open
	}
	text, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(text)
}

func localDevice(t *testing.T) (port string) {
	t.Helper()
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "device")
	}))
	t.Cleanup(device.Close)
	_, port, err := net.SplitHostPort(device.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestAllSitesDoesNotIncludeTheLocalNetwork(t *testing.T) {
	port := localDevice(t)
	proxy, _ := newTestProxy(t, nil)
	proxy.setAllowlist([]string{"*.localhost", "*.0.0.1"}, true)
	for _, scheme := range []string{"http", "https"} {
		for _, host := range []string{"127.0.0.1", "localhost"} {
			if code, text := proxyGet(t, proxy, scheme, net.JoinHostPort(host, port)); code != http.StatusForbidden ||
				!strings.Contains(text, "this computer itself") {
				t.Errorf("%s://%s: %d %s", scheme, host, code, text)
			}
		}
	}
}

func TestListedLocalAddress(t *testing.T) {
	port := localDevice(t)
	proxy, _ := newTestProxy(t, []string{"127.0.0.1"})
	for _, allowAll := range []bool{false, true} {
		proxy.setAllowlist([]string{"127.0.0.1"}, allowAll)
		for _, scheme := range []string{"http", "https"} {
			if code, text := proxyGet(t, proxy, scheme, "127.0.0.1:"+port); code != http.StatusOK {
				t.Errorf("listed %s, all sites %v: %d %s", scheme, allowAll, code, text)
			}
			// Another spelling of a local address is another entry.
			if code, _ := proxyGet(t, proxy, scheme, "localhost:"+port); code != http.StatusForbidden {
				t.Errorf("not listed %s, all sites %v: %d", scheme, allowAll, code)
			}
		}
	}
}

func TestLocalAddressAllowedInTheDialog(t *testing.T) {
	port := localDevice(t)
	proxy, _ := newTestProxy(t, []string{"example.com"})
	proxy.allowTemporarily("127.0.0.1", time.Hour)
	if code, text := proxyGet(t, proxy, "http", "127.0.0.1:"+port); code != http.StatusOK {
		t.Errorf("allowed once: %d %s", code, text)
	}
	proxy.allowTemporarily("127.0.0.1", -time.Second)
	if code, _ := proxyGet(t, proxy, "http", "127.0.0.1:"+port); code != http.StatusForbidden {
		t.Errorf("the permission has ended: %d", code)
	}
}

// fakeDNS answers every name of the table and counts the questions.
func fakeDNS(t *testing.T, names map[string][]string) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 1500)
		asked := map[string]int{}
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var question dnsmessage.Message
			if question.Unpack(buf[:n]) != nil || len(question.Questions) != 1 {
				continue
			}
			q := question.Questions[0]
			answer := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: question.ID, Response: true, RecursionAvailable: true},
				Questions: question.Questions,
			}
			name := strings.TrimSuffix(strings.ToLower(q.Name.String()), ".")
			addresses, ok := names[name]
			if !ok {
				answer.RCode = dnsmessage.RCodeNameError
			} else if q.Type == dnsmessage.TypeA {
				// The next question gets the next address, like a rebinding server does.
				address := addresses[min(asked[name], len(addresses)-1)]
				asked[name]++
				answer.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class},
					Body:   &dnsmessage.AResource{A: [4]byte(net.ParseIP(address).To4())},
				}}
			}
			packed, err := answer.Pack()
			if err == nil {
				_, _ = conn.WriteTo(packed, from)
			}
		}
	}()
	old := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", conn.LocalAddr().String())
	}}
	t.Cleanup(func() {
		net.DefaultResolver = old
		_ = conn.Close()
	})
}

// The owner of a public name can point it at a device at home, also after the first
// answer. Allowing the name does not allow that.
func TestPublicNameThatLeadsHome(t *testing.T) {
	port := localDevice(t)
	fakeDNS(t, map[string][]string{
		"rebind.example.com": {"127.0.0.1"},
		"home.example.com":   {"192.168.77.1"},
		"nas.lan":            {"127.0.0.1"},
	})
	DefaultApprovals().AddAlwaysAllowed("rebind.example.com")
	proxy, _ := newTestProxy(t, nil)
	proxy.allowTemporarily("home.example.com", time.Hour)
	for _, list := range [][]string{{"rebind.example.com", "home.example.com"}, {"*.example.com", "127.0.0.1", "192.168.77.1"}} {
		for _, allowAll := range []bool{false, true} {
			proxy.setAllowlist(list, allowAll)
			for _, scheme := range []string{"http", "https"} {
				for _, host := range []string{"rebind.example.com", "home.example.com"} {
					code, text := proxyGet(t, proxy, scheme, host+":"+port)
					if code != http.StatusForbidden || !strings.Contains(text, "leads to an address in the local network") {
						t.Errorf("%s://%s, all sites %v: %d %s", scheme, host, allowAll, code, text)
					}
				}
			}
		}
	}
	if reason := proxy.refused.since("rebind.example.com", time.Time{}); !strings.Contains(reason, "leads to") {
		t.Errorf("the tool finds no reason: %q", reason)
	}

	// A local name that the user allowed is meant to lead home.
	proxy.setAllowlist([]string{"nas.lan"}, false)
	if code, text := proxyGet(t, proxy, "http", "nas.lan:"+port); code != http.StatusOK {
		t.Errorf("local name: %d %s", code, text)
	}
}

func TestPicoclawItselfIsNeverOpened(t *testing.T) {
	port := localDevice(t)
	number, _ := strconv.Atoi(port)
	SetOwnPorts(func() []int { return []int{1, number} })
	t.Cleanup(func() { SetOwnPorts(nil) })
	fakeDNS(t, map[string][]string{"nas.lan": {"127.0.0.1"}})

	hosts := []string{"127.0.0.1", "nas.lan"}
	// Under an own address in the network it is the same page. The connection is
	// refused before it is made, so nothing has to listen there.
	addresses, _ := net.InterfaceAddrs()
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() {
			hosts = append(hosts, network.IP.String())
		}
	}
	proxy, _ := newTestProxy(t, hosts)
	for _, host := range hosts {
		for _, scheme := range []string{"http", "https"} {
			if code, text := proxyGet(t, proxy, scheme, net.JoinHostPort(host, port)); code != http.StatusForbidden ||
				!strings.Contains(text, "PicoClaw itself") {
				t.Errorf("%s://%s: %d %s", scheme, host, code, text)
			}
		}
	}
	// Other programs on this computer stay possible.
	if code, _ := proxyGet(t, proxy, "http", "127.0.0.1:"+localDevice(t)); code != http.StatusOK {
		t.Errorf("another program: %d", code)
	}
}

// The browser has to see a redirect. If the proxy followed it, the first site could
// read the page of the second one.
func TestRedirectGoesBackToTheBrowser(t *testing.T) {
	port := localDevice(t)
	first := httptest.NewServer(http.RedirectHandler("http://localhost:"+port+"/", http.StatusFound))
	defer first.Close()
	proxy, _ := newTestProxy(t, []string{"127.0.0.1", "localhost"})
	code, text := proxyGet(t, proxy, "http", first.Listener.Addr().String())
	if code != http.StatusFound || strings.Contains(text, "device") {
		t.Errorf("%d %s", code, text)
	}
}

func TestHostScope(t *testing.T) {
	for host, want := range map[string]LocalScope{
		"192.168.1.50": ScopeNetwork, "10.0.0.1": ScopeNetwork, "172.20.1.1": ScopeNetwork, "100.106.1.2": ScopeNetwork,
		"169.254.169.254": ScopeNetwork, "fd00::5": ScopeNetwork, "[fd00::5]": ScopeNetwork, "fe80::1": ScopeNetwork,
		"nas": ScopeNetwork, "NAS.": ScopeNetwork, "homeassistant.local": ScopeNetwork, "tv.lan": ScopeNetwork,
		"box.home.arpa": ScopeNetwork, "box.home": ScopeNetwork, "db.internal": ScopeNetwork,
		"127.0.0.1": ScopeComputer, "localhost": ScopeComputer, "app.localhost": ScopeComputer, "::1": ScopeComputer,
		"0.0.0.0": ScopeComputer, "::ffff:127.0.0.1": ScopeComputer,
		"wikipedia.org": ScopePublic, "en.wikipedia.org": ScopePublic, "web.archive.org": ScopePublic, "8.8.8.8": ScopePublic,
		"local": ScopeNetwork, "local.example": ScopePublic, "homeassistant.local.evil.com": ScopePublic, "": ScopePublic,
	} {
		if got := HostScope(host); got != want {
			t.Errorf("HostScope(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestIPv6InTheList(t *testing.T) {
	for _, entry := range []string{"fd00::5", "[fd00::5]", "http://[FD00::5]:8123/x", "[fd00::5]:8123", "fd00:0:0::5"} {
		if got := NormalizeDomainPattern(entry); got != "fd00::5" {
			t.Errorf("%q = %q", entry, got)
		}
	}
	if !HostAllowed("fd00::5", []string{"[fd00::5]"}) || HostAllowed("fd00::6", []string{"fd00::5"}) {
		t.Error("an IPv6 entry does not match its address")
	}
}

// The kind of list that 0.1.68 wrote keeps its meaning.
func TestListOfWebsitesStaysTheSame(t *testing.T) {
	list := []string{"wikipedia.org", "*.wikipedia.org", "*.wikimedia.org", "archive.org", "*.archive.org", "archive.ph"}
	client := &Client{domains: normalizeDomainPatterns(list)}
	proxy, _ := newTestProxy(t, list)
	for host, want := range map[string]bool{
		"wikipedia.org": true, "tr.wikipedia.org": true, "upload.wikimedia.org": true, "archive.org": true,
		"web.archive.org": true, "archive.ph": true, "www.archive.ph": false, "example.net": false, "192.168.1.1": false,
	} {
		if got := client.IsDomainAllowed(host); got != want {
			t.Errorf("tool: %s = %v", host, got)
		}
		if got := proxy.hostAllowed(host); got != want {
			t.Errorf("proxy: %s = %v", host, got)
		}
	}
}

func TestDialogSaysWhatIsAllowed(t *testing.T) {
	store := NewApprovalStore()
	for domain, want := range map[string]LocalScope{
		"192.168.1.50": ScopeNetwork, "homeassistant.local": ScopeNetwork, "localhost": ScopeComputer, "example.com": ScopePublic,
	} {
		done := make(chan ApprovalDecision, 1)
		go func() { done <- store.Request(context.Background(), domain, time.Minute) }()
		var pending []PendingApproval
		for len(pending) == 0 {
			pending = store.List()
		}
		if pending[0].Domain != domain || pending[0].Scope != want {
			t.Errorf("%s: %+v", domain, pending[0])
		}
		store.Resolve(pending[0].ID, Deny)
		<-done
	}
}
