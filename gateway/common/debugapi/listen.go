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

package debugapi

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// listenPrivate creates a unix socket at path that only the current user can open.
//
// The socket is bound inside a new directory that only this user can enter, given mode 0600 and
// then moved to path. So it never exists with wider permissions, whatever the umask is, and the
// process-wide umask is left alone. Moving it also replaces the socket a killed process left, but
// not one that a running process still serves.
func listenPrivate(path string) (net.Listener, error) {
	// Processes that start at the same time take turns, so that none replaces the socket another
	// has just put in place. Closing the directory ends the lock.
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err := syscall.Flock(int(parent.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}

	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode().Type() != fs.ModeSocket:
		return nil, errors.New("a file that is not a socket is in the way")
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
		conn.Close()
		return nil, errors.New("another process serves it")
	}

	dir, err := os.MkdirTemp(filepath.Dir(path), ".debug-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	private := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: private, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// The socket is moved below, so closing the listener must not remove the old name.
	listener.SetUnlinkOnClose(false)
	if err := errors.Join(os.Chmod(private, 0o600), os.Rename(private, path)); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}
