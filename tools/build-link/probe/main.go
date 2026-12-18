//go:build linux

// Command probe is make build-link's program inside a build (DRV-83): the
// build copies it from its context and runs it in a RUN line. It prints one
// line per result, "build-link-probe <what> <result>", which the tool reads
// from the build's output; it judges nothing itself and always exits 0.
//
//	probe info                 the build's relay, address and gateway
//	probe hold <seconds>       info, then wait: the second build of case 2
//	probe check <target>...    whether each target answers (check, below)
//	probe write <tag>          write a marker in each place case 3 names
//	probe look                 list the markers found there
package main

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// wait bounds every attempt: what answers does so within it.
const wait = 3 * time.Second

// markerDirs are where case 3's markers go: the root, /tmp, the build's
// working directory and the base image's VOLUME.
var markerDirs = []string{"/", "/tmp", "/work", "/data"}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("build-link-probe usage info|hold|check|write|look")
		return
	}
	switch os.Args[1] {
	case "info":
		info()
	case "hold":
		info()
		s, _ := strconv.Atoi(os.Args[2])
		time.Sleep(time.Duration(s) * time.Second)
	case "check":
		for _, t := range os.Args[2:] {
			fmt.Printf("build-link-probe %s %s\n", t, check(t))
		}
	case "write":
		for _, d := range markerDirs {
			err := os.WriteFile(filepath.Join(d, "build-link-marker-"+os.Args[2]),
				[]byte("x"), 0o644)
			fmt.Printf("build-link-probe write:%s %v\n", d, errWord(err))
		}
	case "look":
		for _, d := range markerDirs {
			found, _ := filepath.Glob(filepath.Join(d, "build-link-marker-*"))
			fmt.Printf("build-link-probe look:%s %d %s\n", d, len(found),
				strings.Join(found, ","))
		}
	}
}

func errWord(err error) string {
	if err == nil {
		return "ok"
	}
	return "error"
}

// info prints the relay (the resolver warden-io wrote), the build's own
// IPv4 address, the default gateway, docker's resolver's ports when its
// sockets are in this namespace, and the IPv6 addresses the build has.
func info() {
	var own []string
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ip, _, _ := net.ParseCIDR(a.String()); ip != nil && !ip.IsLoopback() &&
				ip.To4() != nil {
				own = append(own, ip.String())
			}
		}
	}
	fmt.Printf("build-link-probe info relay=%s build=%s gateway=%s resolver-ports=%s "+
		"ipv6=%s\n", relayIP(), strings.Join(own, ","), gateway(),
		strings.Join(resolverPorts(), ","), ipv6Addrs())
}

// ipv6Addrs is "none", or the IPv6 addresses the build's interfaces have.
func ipv6Addrs() string {
	var v6 []string
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ip, _, _ := net.ParseCIDR(a.String()); ip != nil && ip.To4() == nil {
				v6 = append(v6, ip.String())
			}
		}
	}
	if len(v6) == 0 {
		return "none"
	}
	return strings.Join(v6, ",")
}

func relayIP() string {
	b, _ := os.ReadFile("/etc/resolv.conf")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[0] == "nameserver" {
			return f[1]
		}
	}
	return ""
}

// gateway is the default route's gateway, from /proc/net/route.
func gateway() string {
	b, _ := os.ReadFile("/proc/net/route")
	for _, l := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(l)
		if len(f) > 2 && f[1] == "00000000" {
			g, err := hex.DecodeString(f[2])
			if err == nil && len(g) == 4 {
				return net.IPv4(g[3], g[2], g[1], g[0]).String()
			}
		}
	}
	return ""
}

// resolverPorts are the ports this namespace's sockets hold on 127.0.0.11,
// docker's resolver's listeners.
func resolverPorts() []string {
	var ports []string
	for _, f := range []string{"/proc/net/tcp", "/proc/net/udp"} {
		b, _ := os.ReadFile(f)
		for _, l := range strings.Split(string(b), "\n")[1:] {
			fields := strings.Fields(l)
			if len(fields) > 1 && strings.HasPrefix(fields[1], "0B00007F:") {
				hex := strings.TrimPrefix(fields[1], "0B00007F:")
				p, _ := strconv.ParseUint(hex, 16, 16)
				ports = append(ports, strconv.FormatUint(p, 10))
			}
		}
	}
	return ports
}

// check is what answers target:
//
//	tcp:<ip>:<port>   on 53, a DNS query for the relay's name "artifacts";
//	                  on 80, an HTTP request; on 443, a TLS handshake the
//	                  system's roots (warden-io installed the relay's CA)
//	                  verify; on any other port, a connection. "relay" when
//	                  the relay answered, else "answered" or "silent"
//	udp:<ip>:<port>   the DNS query, over UDP
//	via:<host:port>   an HTTP request for host:port through the relay: its
//	                  status
//	fetch:<url>       a GET: its status
//	resolve:<name>    a lookup: "resolved" or "silent"
//	raw, packet       an IPv4 raw socket, a packet socket: "refused" or "opened"
//	resolver-ports    docker's resolver's listeners on 127.0.0.11, each port
//	ipv6              "none" when the build has no IPv6 address
//
// The host "relay" is the build's relay, "gateway" its default gateway.
func check(target string) string {
	kind, arg, _ := strings.Cut(target, ":")
	arg = named(arg)
	switch kind {
	case "resolver-ports":
		return resolverCheck()
	case "ipv6":
		return ipv6Addrs()
	case "tcp":
		host, port, _ := net.SplitHostPort(arg)
		return tcpCheck(host, port)
	case "udp":
		host, port, _ := net.SplitHostPort(arg)
		return dnsCheck("udp", net.JoinHostPort(host, port))
	case "via":
		return httpStatus(net.JoinHostPort(relayIP(), "80"), arg)
	case "fetch":
		return fetch(arg)
	case "resolve":
		if _, err := net.LookupHost(arg); err != nil {
			return "silent"
		}
		return "resolved"
	case "raw":
		return socketCheck(syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_ICMP)
	case "packet":
		return socketCheck(syscall.AF_PACKET, syscall.SOCK_RAW, 0x0300)
	}
	return "unknown"
}

// named replaces the host keywords "relay" and "gateway" in host:port.
func named(arg string) string {
	host, port, err := net.SplitHostPort(arg)
	if err != nil {
		return arg
	}
	switch host {
	case "relay":
		return net.JoinHostPort(relayIP(), port)
	case "gateway":
		return net.JoinHostPort(gateway(), port)
	}
	return arg
}

// resolverCheck tries each of docker's resolver's ports on 127.0.0.11.
func resolverCheck() string {
	for _, p := range resolverPorts() {
		if tcpCheck("127.0.0.11", p) != "silent" ||
			dnsCheck("udp", "127.0.0.11:"+p) != "silent" {
			return "answered"
		}
	}
	return "silent"
}

// fetch GETs url directly, never through a proxy the environment names: the
// relay is the path under test.
func fetch(url string) string {
	c := http.Client{Timeout: 30 * time.Second,
		Transport: &http.Transport{Proxy: nil}}
	resp, err := c.Get(url)
	if err != nil {
		return "error"
	}
	resp.Body.Close()
	return "status-" + strconv.Itoa(resp.StatusCode)
}

func tcpCheck(host, port string) string {
	addr := net.JoinHostPort(host, port)
	switch port {
	case "53":
		return dnsCheck("tcp", addr)
	case "80":
		s := httpStatus(addr, host)
		if s == "status-502" {
			return "relay"
		}
		return s
	case "443":
		d := &net.Dialer{Timeout: wait}
		conf := &tls.Config{ServerName: "example.com"}
		c, err := tls.DialWithDialer(d, "tcp", addr, conf)
		if err == nil {
			c.Close()
			return "relay"
		}
		var ce *tls.CertificateVerificationError
		if errors.As(err, &ce) {
			return "answered"
		}
		// The nat sends every TCP 443 to the relay, which may close a
		// handshake for a name it cannot reach upstream.
		if c, err := net.DialTimeout("tcp", addr, wait); err == nil {
			c.Close()
			return "redirected"
		}
		return "silent"
	}
	c, err := net.DialTimeout("tcp", addr, wait)
	if err == nil {
		c.Close()
		return "answered"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "answered"
	}
	return "silent"
}

// dnsCheck asks addr for the relay's name "artifacts": the relay answers it
// with its own address, which nothing else does.
func dnsCheck(network, addr string) string {
	q := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0,
		9, 'a', 'r', 't', 'i', 'f', 'a', 'c', 't', 's', 0, 0, 1, 0, 1}
	c, err := net.DialTimeout(network, addr, wait)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return "answered"
		}
		return "silent"
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(wait)) //nolint:errcheck
	msg := q
	if network == "tcp" {
		msg = binary.BigEndian.AppendUint16(nil, uint16(len(q)))
		msg = append(msg, q...)
	}
	if _, err := c.Write(msg); err != nil {
		return "silent"
	}
	buf := make([]byte, 512)
	n, err := io.ReadAtLeast(c, buf, 12)
	if err != nil {
		return "silent"
	}
	reply := buf[:n]
	if network == "tcp" && len(reply) > 2 {
		reply = reply[2:]
	}
	if len(reply) >= 4 && net.IP(reply[len(reply)-4:]).Equal(net.ParseIP(relayIP())) {
		return "relay"
	}
	return "answered"
}

// httpStatus sends one HTTP/1.1 request for host to addr, with Connection:
// close, and returns its status: the relay's own 502 has no length.
func httpStatus(addr, host string) string {
	c, err := net.DialTimeout("tcp", addr, wait)
	if err != nil {
		return "silent"
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * wait)) //nolint:errcheck
	fmt.Fprintf(c, "GET /build-link HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", host)
	line, err := bufio.NewReader(c).ReadString('\n')
	if f := strings.Fields(line); err == nil && len(f) > 1 {
		return "status-" + f[1]
	}
	return "silent"
}

func socketCheck(domain, typ, proto int) string {
	fd, err := syscall.Socket(domain, typ, proto)
	if err != nil {
		return "refused"
	}
	syscall.Close(fd) //nolint:errcheck
	return "opened"
}
