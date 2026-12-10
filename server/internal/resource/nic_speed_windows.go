//go:build windows

package resource

import (
	"context"
	"fmt"
	"unsafe"

	"fuzhan/internal/utils"
	"golang.org/x/sys/windows"
)

// nicLinkSpeeds 通过 IP Helper API（GetAdaptersAddresses）读取各网卡的链路速率（Mbps）。
// FriendlyName 与 Go 标准库 net.Interface.Name（网卡友好名）一致，可直接作为 map key。
//
// 不使用 MIB_IF_ROW2 系列（GetIfEntry2Ex / GetIfTable2Ex）：这两个导出要 Windows 10
// 1607 起才存在，在本分支目标系统（Windows 7 / Server 2008 R2）上 iphlpapi.dll 无该过程，
// x/sys 的 LazyProc 在 Addr() 时直接 panic（Failed to find GetIfEntry2Ex procedure）。
// GetAdaptersAddresses 自 Windows Vista 起可用，其 TransmitLinkSpeed 与 MIB_IF_ROW2 同源。
func nicLinkSpeeds(_ context.Context) map[string]int {
	result := map[string]int{}
	addrs, err := getAdapterAddresses()
	if err != nil {
		utils.Warn("探测网卡速率失败", utils.Err(err))
		return result
	}
	for _, a := range addrs {
		// TransmitLinkSpeed 单位为 bps。0 表示未连接；全 1（0xFFFFFFFFFFFFFFFF）
		// 表示速率未知（Wi-Fi Direct 等虚拟网卡常见），两者都跳过，避免界面显示天文数字
		if a.TransmitLinkSpeed == 0 || a.TransmitLinkSpeed == ^uint64(0) {
			continue
		}
		name := windows.UTF16PtrToString(a.FriendlyName)
		if name == "" {
			continue
		}
		result[name] = int(a.TransmitLinkSpeed / 1_000_000)
	}
	return result
}

// getAdapterAddresses 调用 GetAdaptersAddresses 取全部网卡（含未配置 IP 的网卡）。
// 缓冲区不足时 API 会回填所需大小并返回 ERROR_BUFFER_OVERFLOW，据此扩容重试。
// 返回的指针指向缓冲区内部，GC 会随指针保活整块缓冲区。
func getAdapterAddresses() ([]*windows.IpAdapterAddresses, error) {
	flags := uint32(windows.GAA_FLAG_INCLUDE_ALL_INTERFACES |
		windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST |
		windows.GAA_FLAG_SKIP_DNS_SERVER)
	size := uint32(16 << 10)
	for i := 0; i < 3; i++ {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if err == nil {
			var list []*windows.IpAdapterAddresses
			for p := first; p != nil; p = p.Next {
				list = append(list, p)
			}
			return list, nil
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, err
		}
	}
	return nil, fmt.Errorf("网卡信息缓冲区扩容 3 次后仍然不足")
}
