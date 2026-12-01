package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const maxFetchBytes = 1 << 20

var errFetchDenied = fmt.Errorf("fetch denied")

func classifyIP(ip net.IP) error {
	if ip == nil {
		return errFetchDenied
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return errFetchDenied
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64 {
		return errFetchDenied
	}

	return nil
}

func hostDenied(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return true
	}
	switch host {
	case "localhost", "luna", "natasha", "aria", "romanoff":
		return true
	}
	for _, suffix := range []string{"vivabikini.com", "local", "fakedoor.store"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}

	return false
}

func checkFetchHost(host string, lookup func(string) ([]net.IP, error)) error {
	if hostDenied(host) {
		return errFetchDenied
	}
	if ip := net.ParseIP(host); ip != nil {
		return classifyIP(ip)
	}
	if lookup == nil {
		return fmt.Errorf("no resolver")
	}
	ips, err := lookup(host)
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return errFetchDenied
	}
	for _, ip := range ips {
		if err := classifyIP(ip); err != nil {
			return err
		}
	}

	return nil
}

func checkFetchURL(raw string, lookup func(string) ([]net.IP, error)) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errFetchDenied
	}
	host := u.Hostname()
	if host == "" {
		return errFetchDenied
	}

	return checkFetchHost(host, lookup)
}

func defaultLookup(host string) ([]net.IP, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ips = append(ips, addr.IP)
	}

	return ips, nil
}

func SafeFetch(ctx context.Context, rawURL string) (string, error) {
	if err := checkFetchURL(rawURL, defaultLookup); err != nil {
		return "", err
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if err := checkFetchHost(host, defaultLookup); err != nil {
				return nil, err
			}
			ips, err := defaultLookup(host)
			if err != nil {
				return nil, err
			}
			var first net.IP
			for _, ip := range ips {
				if classifyIP(ip) == nil {
					first = ip
					break
				}
			}
			if first == nil {
				return nil, errFetchDenied
			}

			return dialer.DialContext(ctx, network, net.JoinHostPort(first.String(), port))
		},
	}
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errFetchDenied
			}

			return checkFetchURL(req.URL.String(), defaultLookup)
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "milla-fetch")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("fetch status %d", resp.StatusCode)
	}
	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if ctype != "" && !strings.Contains(ctype, "text/") && !strings.Contains(ctype, "application/json") && !strings.Contains(ctype, "application/xhtml") {
		return "", errFetchDenied
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxFetchBytes {
		return "", fmt.Errorf("fetch too large")
	}
	text := string(body)
	if strings.Contains(ctype, "html") || strings.Contains(strings.ToLower(text), "<html") {
		text = htmlToText(text)
	}

	return strings.TrimSpace(text), nil
}

func htmlToText(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
			b.WriteByte(' ')
		case !inTag:
			if unicode.IsSpace(r) {
				b.WriteByte(' ')
			} else {
				b.WriteRune(r)
			}
		}
	}

	return strings.Join(strings.Fields(b.String()), " ")
}
