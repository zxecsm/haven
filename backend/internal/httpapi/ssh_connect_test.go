package httpapi

import (
	"fmt"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSSHKeepaliveAcceptsRequestFailure(t *testing.T) {
	server := newSSHTestMockServer(t)
	client, err := ssh.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", server.port), &ssh.ClientConfig{
		User:            "tester",
		Auth:            []ssh.AuthMethod{ssh.Password("pass")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial mock ssh: %v", err)
	}
	defer client.Close()

	// mock SSH 服务端对所有全局请求都回复 REQUEST_FAILURE，OpenSSH/Dropbear 对
	// keepalive@openssh.com 也是如此；这种回复仍证明连接存活。
	stop := sshStartKeepaliveWithOptions(client, 30*time.Millisecond, 25*time.Millisecond, 2)
	defer stop()

	time.Sleep(250 * time.Millisecond)
	if _, _, err := client.SendRequest("probe@example.com", true, nil); err != nil {
		t.Fatalf("keepalive should treat request failure as alive, connection closed: %v", err)
	}
	if got := server.activeConnectionCount(); got != 1 {
		t.Fatalf("expected mock ssh connection to stay open, active=%d", got)
	}
}
