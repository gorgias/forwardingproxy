// Copyright (C) 2018 Betalo AB - All Rights Reserved

package main

import (
	"bufio"
	"fmt"
	"io/ioutil"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestParseBasicProxyAuth(t *testing.T) {
	// Arrange

	cases := []struct {
		name         string
		givenAuth    string
		expectedUser string
		expectedPass string
		expectedAuth bool
	}{
		{
			name:         "ValidAuth",
			givenAuth:    "Basic QWxhZGRpbjpvcGVuIHNlc2FtZQ==",
			expectedUser: "Aladdin",
			expectedPass: "open sesame",
			expectedAuth: true,
		},
		{
			name:         "InvalidAuth",
			givenAuth:    "Basic ####",
			expectedUser: "",
			expectedPass: "",
			expectedAuth: false,
		},
		{
			name:         "InvalidPrefix",
			givenAuth:    "Foo QWxhZGRpbjpvcGVuIHNlc2FtZQ==",
			expectedUser: "",
			expectedPass: "",
			expectedAuth: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Act

			observedUser, observedPass, observedAuth := parseBasicProxyAuth(tc.givenAuth)

			// Assert

			assert.Equal(t, tc.expectedUser, observedUser)
			assert.Equal(t, tc.expectedPass, observedPass)
			assert.Equal(t, tc.expectedAuth, observedAuth)
		})
	}
}

func TestProxyAuthPasswords(t *testing.T) {
	// Arrange

	destServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "dummy-response")
	}))
	defer destServer.Close()

	cases := []struct {
		name         string
		givenPass    string
		givenPass2   string
		sentUser     string
		sentPass     string
		expectedCode int
	}{
		{"OldOnlyAcceptsOld", "old", "", "user", "old", http.StatusOK},
		{"OldOnlyRefusesOther", "old", "", "user", "new", http.StatusProxyAuthRequired},
		{"NewOnlyAcceptsNew", "new", "", "user", "new", http.StatusOK},
		{"NewOnlyRefusesOld", "new", "", "user", "old", http.StatusProxyAuthRequired},
		{"BothAcceptOld", "old", "new", "user", "old", http.StatusOK},
		{"BothAcceptNew", "old", "new", "user", "new", http.StatusOK},
		{"BothRefuseThird", "old", "new", "user", "third", http.StatusProxyAuthRequired},
		{"BothRefuseWrongUser", "old", "new", "other", "new", http.StatusProxyAuthRequired},
		{"EmptySecondRefusesEmpty", "old", "", "user", "", http.StatusProxyAuthRequired},
		{"BothRefuseEmpty", "old", "new", "user", "", http.StatusProxyAuthRequired},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Proxy{
				ForwardingHTTPProxy: NewForwardingHTTPProxy(nil),
				Logger:              zap.NewNop(),
				AuthUser:            "user",
				AuthPass:            tc.givenPass,
				AuthPass2:           tc.givenPass2,
			}
			req := httptest.NewRequest("GET", destServer.URL, nil)
			req.SetBasicAuth(tc.sentUser, tc.sentPass)
			req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
			rec := httptest.NewRecorder()

			// Act

			p.ServeHTTP(rec, req)

			// Assert

			assert.Equal(t, tc.expectedCode, rec.Code)
		})
	}
}

func TestProxyAuthSecondPasswordWithoutFirst(t *testing.T) {
	// Arrange

	destServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "dummy-response")
	}))
	defer destServer.Close()

	cases := []struct {
		name       string
		givenUser  string
		givenPass  string
		givenPass2 string
		sentUser   string
		sentPass   string
	}{
		{"EmptyPassRefusesSecond", "user", "", "new", "user", "new"},
		{"EmptyPassRefusesEmpty", "user", "", "new", "user", ""},
		{"EmptyUserRefusesSecond", "", "old", "new", "", "new"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Proxy{
				ForwardingHTTPProxy: NewForwardingHTTPProxy(nil),
				Logger:              zap.NewNop(),
				AuthUser:            tc.givenUser,
				AuthPass:            tc.givenPass,
				AuthPass2:           tc.givenPass2,
			}
			req := httptest.NewRequest("GET", destServer.URL, nil)
			req.SetBasicAuth(tc.sentUser, tc.sentPass)
			req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
			rec := httptest.NewRecorder()

			// Act

			p.ServeHTTP(rec, req)

			// Assert

			assert.Equal(t, http.StatusProxyAuthRequired, rec.Code)
		})
	}
}

func TestProxyConnectSecondPassword(t *testing.T) {
	// Arrange

	dest, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer dest.Close()
	go func() {
		for {
			conn, err := dest.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	proxyServer := httptest.NewServer(&Proxy{
		Logger:             zap.NewNop(),
		AuthUser:           "user",
		AuthPass:           "old",
		AuthPass2:          "new",
		DestDialTimeout:    time.Second,
		DestReadTimeout:    time.Second,
		DestWriteTimeout:   time.Second,
		ClientReadTimeout:  time.Second,
		ClientWriteTimeout: time.Second,
	})
	defer proxyServer.Close()

	cases := []struct {
		name         string
		sentPass     string
		expectedCode int
	}{
		{"AcceptsSecond", "new", http.StatusOK},
		{"RefusesThird", "third", http.StatusProxyAuthRequired},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", proxyServer.Listener.Addr().String())
			require.NoError(t, err)
			defer conn.Close()

			req, err := http.NewRequest(http.MethodConnect, "http://"+dest.Addr().String(), nil)
			require.NoError(t, err)
			req.Host = dest.Addr().String()
			req.SetBasicAuth("user", tc.sentPass)
			req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
			req.Header.Del("Authorization")

			// Act

			require.NoError(t, req.Write(conn))
			resp, err := http.ReadResponse(bufio.NewReader(conn), req)
			require.NoError(t, err)

			// Assert

			assert.Equal(t, tc.expectedCode, resp.StatusCode)
		})
	}
}

func TestCheckAuthFlags(t *testing.T) {
	cases := []struct {
		name      string
		user      string
		pass      string
		pass2     string
		expectErr bool
	}{
		{"NoAuth", "", "", "", false},
		{"OnePassword", "user", "old", "", false},
		{"TwoPasswords", "user", "old", "new", false},
		{"SecondWithoutFirst", "user", "", "new", true},
		{"SecondWithoutUser", "", "old", "new", true},
		{"SecondOnly", "", "", "new", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkAuthFlags(tc.user, tc.pass, tc.pass2)
			assert.Equal(t, tc.expectErr, err != nil)
		})
	}
}

func TestNewForwardingHTTPProxy(t *testing.T) {
	// Arrange

	// Proxy server

	forwardingHTTPProxy := NewForwardingHTTPProxy(nil)
	proxyServer := httptest.NewServer(forwardingHTTPProxy)
	defer proxyServer.Close()

	proxyServerURL, err := url.Parse(proxyServer.URL)
	require.NoError(t, err)

	// Destination server
	destServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Hop-by-hop headers are removed when sent to the backend.
		// See: https://golang.org/src/net/http/httputil/reverseproxy.go#L129

		_, found := r.Header["Proxy-Authorization"]
		assert.False(t, found)
		assert.Equal(t, "bar", r.Header.Get("Content-type"))

		fmt.Fprintln(w, "dummy-response")
	}))
	defer destServer.Close()

	// Act

	client := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyServerURL),
		},
	}

	req, err := http.NewRequest("GET", destServer.URL, nil)
	require.NoError(t, err)

	req.Header.Set("Proxy-Authorization", "Basic foo")
	req.Header.Set("Content-type", "bar")

	resp, err := client.Do(req)
	require.NoError(t, err)

	// Assert

	b, err := ioutil.ReadAll(resp.Body)
	require.NoError(t, err)

	assert.Equal(t, "dummy-response", strings.TrimSpace(string(b)))
}
