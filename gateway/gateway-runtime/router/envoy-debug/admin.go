/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

// envoyTimeout bounds each wait for Envoy. A large configuration takes it a while to print.
const envoyTimeout = time.Minute

// adminClient calls Envoy's admin interface over its unix socket.
type adminClient struct {
	socketPath string
	http       http.Client
}

func newAdminClient(socketPath string, timeout time.Duration) *adminClient {
	return &adminClient{socketPath: socketPath, http: http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: timeout}
			conn, err := dialer.DialContext(ctx, "unix", socketPath)
			if err != nil {
				return nil, err
			}
			return envoyConn{conn, timeout}, nil
		},
	}}}
}

// envoyConn limits each wait for Envoy. A limit on the whole call would also count the time that
// the output waits for its reader, and cut off a large answer on a slow link or in a pager.
type envoyConn struct {
	net.Conn
	timeout time.Duration
}

func (c envoyConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

// call makes one request and returns the body of a 200 answer, which the caller closes.
func (a *adminClient) call(method, path string) (io.ReadCloser, error) {
	// The host is a placeholder: the transport always dials the socket.
	request, err := http.NewRequest(method, "http://envoy"+path, nil)
	if err != nil {
		return nil, usageError(fmt.Sprintf("%q is not a valid path", path))
	}
	response, err := a.http.Do(request)
	if err != nil {
		return nil, a.explain(err)
	}
	if response.StatusCode == http.StatusOK {
		return response.Body, nil
	}
	defer response.Body.Close()
	page, _, _ := strings.Cut(path, "?")
	switch response.StatusCode {
	case http.StatusForbidden:
		return nil, fmt.Errorf("the gateway does not allow the admin page %s. \"envoy-debug --help\" lists pages to get", page)
	case http.StatusNotFound:
		return nil, fmt.Errorf("Envoy has no admin page %s", page)
	case http.StatusMethodNotAllowed:
		return nil, fmt.Errorf("%s changes Envoy, and get only reads", page)
	}
	line, _ := bufio.NewReader(io.LimitReader(response.Body, 1024)).ReadString('\n')
	return nil, fmt.Errorf("Envoy answered %s: %s", response.Status, strings.TrimSpace(line))
}

// read returns the whole body of a 200 answer.
func (a *adminClient) read(method, path string) ([]byte, error) {
	body, err := a.call(method, path)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	content, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("Envoy's answer is incomplete: %w", err)
	}
	return content, nil
}

// explain turns a failed call into what to check.
func (a *adminClient) explain(err error) error {
	var timeout net.Error
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("Envoy does not answer on %s. Run this in the gateway-runtime container, and check that Envoy is running", a.socketPath)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("not allowed to open %s. Run this as the user Envoy runs as", a.socketPath)
	case errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("Envoy did not answer in time")
	}
	return err
}

// gzipMagic is how a memory profile starts.
var gzipMagic = []byte{0x1f, 0x8b}

// get prints an admin page as Envoy returns it. It only ever sends GET, and Envoy wants POST for
// every page that changes something.
func (c command) get(path string) error {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	body, err := c.admin.call(http.MethodGet, path)
	if err != nil {
		return err
	}
	defer body.Close()
	content := bufio.NewReader(body)
	// Seen when kubectl exec is given -t. A terminal also changes line endings, which would break
	// the profile even if the far end of it is a file.
	if start, _ := content.Peek(len(gzipMagic)); bytes.Equal(start, gzipMagic) && isTerminal(c.stdout) {
		return fmt.Errorf("%s is binary: send it to a file with \"> file.pprof\", and run kubectl exec without -t", path)
	}
	if _, err := io.Copy(c.stdout, content); err != nil {
		return fmt.Errorf("the output is incomplete: %w", err)
	}
	return nil
}

// isTerminal reports whether w is a terminal. The null device is a character device too, but
// takes binary output.
func isTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}
