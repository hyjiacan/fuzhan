package services

import (
	"os"
	"path/filepath"
	"testing"

	"fuzhan/internal/appconfig"
)

// TestMoveFileDirectory 验证目录移动：同一根目录内可整体移动（保留子文件），
// 且拒绝覆盖已存在的目标目录或移动到自身子目录。
func TestMoveFileDirectory(t *testing.T) {
	const rootName = "move_dir_test_root"
	rootDir := t.TempDir()
	appconfig.RootNames[rootName] = rootDir
	defer delete(appconfig.RootNames, rootName)

	if err := os.MkdirAll(filepath.Join(rootDir, "src", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "src", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "src", "inner", "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}

	fs := NewFileService(nil)
	if err := fs.MoveFile(rootName+"/src", rootName+"/dst"); err != nil {
		t.Fatalf("移动目录失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "src")); !os.IsNotExist(err) {
		t.Fatalf("源目录应已被移除, err=%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(rootDir, "dst", "inner", "b.txt")); err != nil || string(data) != "b" {
		t.Fatalf("目标目录内容不正确: data=%q err=%v", data, err)
	}

	// 已存在的目标目录不允许覆盖
	if err := os.MkdirAll(filepath.Join(rootDir, "exist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.MoveFile(rootName+"/dst", rootName+"/exist"); err == nil {
		t.Fatal("目标目录已存在时应返回错误")
	}

	// 不允许移动到自身子目录
	if err := fs.MoveFile(rootName+"/dst", rootName+"/dst/inner/moved"); err == nil {
		t.Fatal("移动到自身子目录时应返回错误")
	}
}
