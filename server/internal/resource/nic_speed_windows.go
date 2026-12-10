//go:build windows

package resource

import (
	"context"
	"net"

	"fuzhan/internal/utils"
	"golang.org/x/sys/windows"
)

// nicLinkSpeeds 通过 IP Helper API（GetIfEntry2Ex）读取各网卡的链路速率（Mbps）。
// MIB_IF_ROW2.Alias 与 Go 标准库 net.Interface.Name（网卡友好名）一致，可直接作为 map key。
// 纯系统调用，不启动外部进程，Windows 7 及以上均可用。
//
// 说明：x/sys v0.45 才提供 GetIfTable2Ex 批量接口；为兼容 Go 1.20 工具链
// （只能用 x/sys v0.30），这里改为按 InterfaceIndex 逐条查询，行为等价。
func nicLinkSpeeds(_ context.Context) map[string]int {
	result := map[string]int{}
	ifaces, err := net.Interfaces()
	if err != nil {
		utils.Warn("枚举网卡失败", utils.Err(err))
		return result
	}
	for _, iface := range ifaces {
		var row windows.MibIfRow2
		row.InterfaceIndex = uint32(iface.Index)
		if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormal, &row); err != nil {
			continue
		}
		// TransmitLinkSpeed 单位为 bps；网卡未连接时为 0，跳过
		if row.TransmitLinkSpeed == 0 {
			continue
		}
		name := windows.UTF16ToString(row.Alias[:])
		if name == "" {
			name = iface.Name
		}
		result[name] = int(row.TransmitLinkSpeed / 1_000_000)
	}
	return result
}
