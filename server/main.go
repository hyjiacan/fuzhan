package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"fuzhan/internal/utils/service"

	"github.com/gin-gonic/gin"
)

func main() {
	checkLegacyToolchain()

	// 命令行参数解析
	createAdmin := flag.String("create-admin", "", "创建管理员用户，格式: username:password")
	configPath := flag.String("c", "", "配置文件路径")
	extractWeb := flag.Bool("extract-web", false, "将嵌入的 web 资源释放到可执行文件所在目录")

	// 服务安装参数（使用 Bool 检测是否存在，Name 参数在后面）
	var installFlag, uninstallFlag, statusFlag bool
	flag.BoolVar(&installFlag, "install", false, "安装服务")
	flag.BoolVar(&uninstallFlag, "uninstall", false, "卸载服务")
	flag.BoolVar(&statusFlag, "status", false, "查看服务状态")
	serviceName := flag.String("name", "fuzhan", "服务名称")
	serviceUser := flag.String("user", "", "服务运行用户 (Linux/macOS)")

	flag.Parse()

	// 提取 web 资源到可执行文件所在目录
	if *extractWeb {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "获取可执行文件路径失败: %v\n", err)
			os.Exit(1)
		}
		targetDir := filepath.Dir(exe)
		if err := extractWebAssets(webAssets, targetDir, "web", "scalar"); err != nil {
			fmt.Fprintf(os.Stderr, "提取失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Web 与 Scalar 资源已释放到 %s 目录\n", targetDir)
		os.Exit(0)
		return
	}

	if installFlag || uninstallFlag || statusFlag {
		installer, err := service.NewServiceInstaller(service.InstallOptions{
			BinaryPath: "",
			ConfigPath: *configPath,
			Name:       *serviceName,
			User:       *serviceUser,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "错误: %v\n", err)
			os.Exit(1)
		}

		if installFlag {
			if err := installer.Install(); err != nil {
				fmt.Fprintf(os.Stderr, "安装失败: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
			return
		} else if uninstallFlag {
			if err := installer.Uninstall(); err != nil {
				fmt.Fprintf(os.Stderr, "卸载失败: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
			return
		} else if statusFlag {
			status, err := installer.Status()
			if err != nil {
				fmt.Fprintf(os.Stderr, "查询状态失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("服务状态: %s\n", status.Message)
			os.Exit(0)
			return
		}
	}

	// 设置为发布模式以提高性能
	gin.SetMode(gin.ReleaseMode)

	// -create-admin：完成基础设施初始化后创建/更新管理员并退出
	if *createAdmin != "" {
		bootstrap(*configPath, *createAdmin)
		return
	}

	// 正常启动（配置加载 → 服务组装 → 路由 → 主循环热重启）
	runServer(*configPath)
}

// checkLegacyToolchain 拒绝用 Go 1.21+ 构建的二进制在 Windows 上启动。
//
// legacy/go1.20 分支需要兼容 Windows Server 2008 R2 / Windows 7；Go 1.21 起 Windows
// runtime 依赖 bcryptprimitives.dll!ProcessPrng（Windows 8+），在旧系统上进程会在启动
// 阶段直接崩溃（Exception 0xc0000005）。用新工具链误编译本分支不会产生任何编译错误，
// 因此在运行期兜底拦截，避免把错误产物交付到旧系统。
func checkLegacyToolchain() {
	if runtime.GOOS != "windows" {
		return
	}
	major, minor, ok := parseGoVersion(runtime.Version())
	if !ok || major != 1 || minor < 21 {
		return
	}
	fmt.Fprintf(os.Stderr, "错误: 当前二进制由 %s 构建，无法在 Windows Server 2008 R2 / Windows 7 上运行\n", runtime.Version())
	fmt.Fprintln(os.Stderr, "原因: Go 1.21+ 的 Windows runtime 依赖 Windows 8 才提供的 bcryptprimitives.dll!ProcessPrng，启动阶段会崩溃")
	fmt.Fprintln(os.Stderr, "处理: 使用本分支的构建脚本（build.ps1 / build.sh，已锁定 GOTOOLCHAIN=go1.20.14）重新构建")
	os.Exit(1)
}

// parseGoVersion 解析 runtime.Version() 的主次版本号（如 "go1.20.14" → 1, 20）。
// 非标准格式（如 "devel go1.27-..."）返回 ok=false，不做拦截。
func parseGoVersion(v string) (major int, minor int, ok bool) {
	if _, err := fmt.Sscanf(strings.TrimPrefix(v, "go"), "%d.%d", &major, &minor); err != nil {
		return 0, 0, false
	}
	return major, minor, true
}
