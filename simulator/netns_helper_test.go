// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.
// SPDX-License-Identifier: Apache-2.0

package simulator

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestNetnsHelperInit pins that a test binary with no TestMain serves as a netns helper when the runtime
// re-executes it: init runs first and exits, so the tests never start. The socket's directory does not exist,
// so the helper fails to listen and exits 1 with its error, rather than serving.
func TestNetnsHelperInit(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "missing", "helper.sock")
	cmd := exec.Command(os.Args[0], "-test.run=^TestNetnsHelperInit$")
	cmd.Env = append(os.Environ(), netnsHelperEnv+"="+sock)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	var exitErr *exec.ExitError
	require.True(t, errors.As(err, &exitErr), "want the helper to exit with an error, got %v", err)
	require.Equal(t, 1, exitErr.ExitCode())
	require.Contains(t, stderr.String(), "netns helper:")
}

// TestNetnsResponseKeepsErrorKind: a failure crossing the helper socket comes back as the error a
// direct op returns, so callers that classify by errno or timeout see the same kind.
func TestNetnsResponseKeepsErrorKind(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ECONNREFUSED, syscall.EHOSTUNREACH} {
		var resp netnsResponse
		resp.setErr(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)})
		err := resp.err("dial", "10.0.2.99:6443")
		require.ErrorIs(t, err, errno)
		var oe *net.OpError
		require.ErrorAs(t, err, &oe)
		require.Equal(t, "dial", oe.Op)
	}

	var resp netnsResponse
	resp.setErr(&net.OpError{Op: "dial", Net: "tcp", Err: netnsTimeout("i/o timeout")})
	var ne net.Error
	require.ErrorAs(t, resp.err("dial", "10.0.2.99:6443"), &ne)
	require.True(t, ne.Timeout())

	require.NoError(t, netnsResponse{}.err("dial", "10.0.2.99:6443"))
	require.EqualError(t, netnsResponse{Error: "unknown op x"}.err("x", ""), "unknown op x")
}

// blackholedAddr returns a loopback address whose connects hang: its listener has a backlog of 0 and
// the returned connections fill it, so further SYNs are dropped until the dialer's timeout.
func blackholedAddr(t *testing.T) string {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Close(fd) })
	require.NoError(t, syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}))
	require.NoError(t, syscall.Listen(fd, 0))
	sa, err := syscall.Getsockname(fd)
	require.NoError(t, err)
	addr := (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: sa.(*syscall.SockaddrInet4).Port}).String()

	for range 8 {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			t.Cleanup(func() { _ = c.Close() })
		}
	}
	return addr
}

// TestNetnsHelperServesConcurrently pins that a dial blocked on an unresponsive address does not hold up
// other requests, and that a shutdown request still ends the helper while one is outstanding.
func TestNetnsHelperServesConcurrently(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "helper.sock")
	done := make(chan error, 1)
	go func() { done <- ServeNetnsHelper(sock, 0) }()
	require.Eventually(t, func() bool { _, err := os.Stat(sock); return err == nil }, 5*time.Second, 10*time.Millisecond)
	h := &netnsHelper{socket: sock}

	live, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = live.Close() })

	dead := blackholedAddr(t)
	blocked := make(chan error, 1)
	go func() {
		c, err := h.Dial(dead)
		if err == nil {
			_ = c.Close()
		}
		blocked <- err
	}()
	time.Sleep(300 * time.Millisecond)

	start := time.Now()
	c, err := h.Dial(live.Addr().String())
	require.NoError(t, err)
	_ = c.Close()
	require.Less(t, time.Since(start), time.Second, "a live dial waited behind a blocked one")
	select {
	case err := <-blocked:
		t.Fatalf("the blackholed dial finished early (%v), so the test did not overlap them", err)
	default:
	}

	require.NoError(t, h.shutdown())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the helper did not stop after a shutdown request")
	}
}
