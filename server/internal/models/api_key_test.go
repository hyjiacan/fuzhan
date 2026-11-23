package models

import "testing"

func TestNormalizeAllowedPaths(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"空表示所有路径", "", ""},
		{"星号表示所有路径", "*", ""},
		{"斜杠表示所有路径", "/", ""},
		{"单条路径补前导斜杠", "docs", "/docs"},
		{"多行与逗号分隔", "/docs\n/docs/public, other/sub/", "/docs\n/docs/public\n/other/sub"},
		{"去重并保留顺序", "/docs\n/docs\n/a", "/docs\n/a"},
	}
	for _, tc := range cases {
		got, err := NormalizeAllowedPaths(tc.raw)
		if err != nil {
			t.Fatalf("%s: 规范化失败: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: 期望 %q，实际 %q", tc.name, tc.want, got)
		}
	}

	if _, err := NormalizeAllowedPaths("/docs/../etc"); err == nil {
		t.Error("包含 .. 的路径应被拒绝")
	}
}

func TestAllowsPath(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		path  string
		allow bool
	}{
		{"未配置允许所有", "", "/any/file.txt", true},
		{"通配允许所有", "*", "/any/file.txt", true},
		{"精确目录", "/docs", "/docs", true},
		{"目录子路径", "/docs", "/docs/sub/a.txt", true},
		{"目录前缀不误伤", "/docs", "/docs2/a.txt", false},
		{"子目录外", "/docs/public", "/docs/private/a.txt", false},
		{"多路径命中其一", "/docs\n/media", "/media/a.txt", true},
		{"多路径均不命中", "/docs\n/media", "/other/a.txt", false},
		{"根路径默认拒绝", "/docs", "/", false},
	}
	for _, tc := range cases {
		if got := AllowsPath(tc.raw, tc.path); got != tc.allow {
			t.Errorf("%s: AllowsPath(%q, %q) = %v，期望 %v", tc.name, tc.raw, tc.path, got, tc.allow)
		}
	}
}

func TestNormalizeAllowedIPs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"空表示不限制", "", ""},
		{"星号表示不限制", "*", ""},
		{"斜杠表示不限制", "/", ""},
		{"单个 IP 补全 /32", "192.168.1.10", "192.168.1.10/32"},
		{"CIDR 保留网段", "10.0.0.0/8", "10.0.0.0/8"},
		{"多行与逗号分隔", "192.168.1.10\n10.0.0.0/8, 172.16.0.1", "192.168.1.10/32\n10.0.0.0/8\n172.16.0.1/32"},
		{"去重并保留顺序", "10.0.0.0/8\n10.0.0.0/8", "10.0.0.0/8"},
		{"IPv6 单地址补全 /128", "::1", "::1/128"},
	}
	for _, tc := range cases {
		got, err := NormalizeAllowedIPs(tc.raw)
		if err != nil {
			t.Fatalf("%s: 规范化失败: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: 期望 %q，实际 %q", tc.name, tc.want, got)
		}
	}

	for _, bad := range []string{"10.0.0.999", "not-an-ip", "10.0.0.0/33"} {
		if _, err := NormalizeAllowedIPs(bad); err == nil {
			t.Errorf("非法 IP 应被拒绝: %s", bad)
		}
	}
}

func TestAllowsIP(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		ip    string
		allow bool
	}{
		{"未配置允许所有", "", "8.8.8.8", true},
		{"通配允许所有", "*", "8.8.8.8", true},
		{"精确 IP 命中", "192.168.1.10", "192.168.1.10", true},
		{"精确 IP 不命中", "192.168.1.10", "192.168.1.11", false},
		{"网段命中", "10.0.0.0/8", "10.20.30.40", true},
		{"网段不命中", "10.0.0.0/8", "11.0.0.1", false},
		{"多条目命中其一", "192.168.1.10\n10.0.0.0/8", "10.1.1.1", true},
		{"配置限制但来源为空则拒绝", "192.168.1.10", "", false},
		{"配置限制但来源非法则拒绝", "192.168.1.10", "not-an-ip", false},
	}
	for _, tc := range cases {
		if got := AllowsIP(tc.raw, tc.ip); got != tc.allow {
			t.Errorf("%s: AllowsIP(%q, %q) = %v，期望 %v", tc.name, tc.raw, tc.ip, got, tc.allow)
		}
	}
}
