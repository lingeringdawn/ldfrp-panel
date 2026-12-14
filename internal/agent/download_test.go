package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 下载到的内容必须和面板给的哈希一致，不一致就当作被换过。
func TestDownloadToVerifiesSHA256(t *testing.T) {
	payload := make([]byte, 1<<20+16)
	for i := range payload {
		payload[i] = byte(i % 251)
	}

	sum := sha256.Sum256(payload)
	good := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir, err := os.MkdirTemp("", "ldfrp-dl-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	near := filepath.Join(dir, "ldfrpd")

	path, err := downloadTo(srv.URL, near, good)
	if err != nil {
		t.Fatalf("哈希正确时不该失败：%v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("下载的文件不存在：%v", err)
	}

	// 哈希不对：必须拒绝，并且不留下文件
	bad := strings.Repeat("0", 64)

	_, err = downloadTo(srv.URL, near, bad)
	if err == nil {
		t.Fatal("哈希不匹配时必须拒绝")
	}

	if !strings.Contains(err.Error(), "校验失败") {
		t.Errorf("错误信息没说清是校验失败：%v", err)
	}

	// 面板没给哈希：同样拒绝。空值放行等于把校验做成可选项。
	_, err = downloadTo(srv.URL, near, "")
	if err == nil {
		t.Fatal("缺少哈希时必须拒绝")
	}

	if !strings.Contains(err.Error(), "没有附带内容哈希") {
		t.Errorf("错误信息没说清是缺哈希：%v", err)
	}
}

// 太小的响应不是程序，即便哈希对得上也不装。
func TestDownloadToRejectsTinyBody(t *testing.T) {
	body := []byte("not a program")
	sum := sha256.Sum256(body)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	dir, err := os.MkdirTemp("", "ldfrp-dl2-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	_, err = downloadTo(srv.URL, filepath.Join(dir, "ldfrpd"), hex.EncodeToString(sum[:]))
	if err == nil {
		t.Fatal("过小的文件必须拒绝")
	}
}
