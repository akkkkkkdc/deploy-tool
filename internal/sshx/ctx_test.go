package sshx

import (
	"context"
	"strings"
	"testing"
	"time"

	"deploytool/internal/fakeserver"
)

// dialFake 连上进程内的假服务器。
func dialFake(t *testing.T, fr *fakeserver.Server) *Conn {
	t.Helper()
	c, _, err := Dial("127.0.0.1", fr.Port(), "deployer", Auth{Password: "s3cret"},
		10*time.Second, nil)
	if err != nil {
		t.Fatalf("连假服务器失败: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestExecCaptureCtxTimeout 远端命令卡住时，超时必须自己把它掐断。
//
// 以前所有远端调用都没有超时 —— 远端不返回，界面就一直等。
func TestExecCaptureCtxTimeout(t *testing.T) {
	fr, err := fakeserver.Start(t.TempDir(), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	start := time.Now()
	_, err = conn.ExecCaptureCtx(context.Background(), "sleep 30", 2*time.Second)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("卡住的命令应该超时返回错误")
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Errorf("错误里应当说清是超时: %v", err)
	}
	if elapsed > 10*time.Second {
		t.Errorf("超时没生效，等了 %s 才返回", elapsed)
	}
}

// TestExecCaptureCtxCancel 用户点了取消，远端命令必须立刻被打断。
func TestExecCaptureCtxCancel(t *testing.T) {
	fr, err := fakeserver.Start(t.TempDir(), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err = conn.ExecCaptureCtx(ctx, "sleep 30", 0)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("取消后应该返回错误")
	}
	if !strings.Contains(err.Error(), "取消") {
		t.Errorf("错误里应当说清是取消: %v", err)
	}
	if elapsed > 10*time.Second {
		t.Errorf("取消没生效，等了 %s 才返回", elapsed)
	}
}

// TestRunStreamCtxCancel 流式命令同样要能被取消打断。
func TestRunStreamCtxCancel(t *testing.T) {
	fr, err := fakeserver.Start(t.TempDir(), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	err = conn.RunStreamCtx(ctx, "sleep 30", func(string) {}, 0)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("取消后应该返回错误")
	}
	if elapsed > 10*time.Second {
		t.Errorf("取消没生效，等了 %s 才返回", elapsed)
	}
}
