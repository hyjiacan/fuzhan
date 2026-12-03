// Package online 提供客户端 IP 在线状态跟踪。
//
// 这里的"在线"与登录状态无关，仅依据最近是否有请求判定：
// 只要某个 IP 在 IdleTimeout 内发起过任一元请求（无论是否登录），
// 即认为该 IP 当前在线。管理端通过 Snapshot 查看在线 IP 及其在线时长。
package online

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"fuzhan/internal/constants"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// IdleTimeout 判断一个 IP 是否"在线"的空闲超时。
// 距上次请求超过该时长未再活动，即视为离线。
const IdleTimeout = 3 * time.Minute

// PruneAfter 内部清理阈值：距上次请求超过该时长即从记录中移除，
// 防止长期不活动的 IP 无限占用内存。
const PruneAfter = 24 * time.Hour

// shardCount 分片数量，取 2 的幂，便于用位与代替取模。
const shardCount = 64

// MaxEntries 跟踪的 IP 条目上限。达到上限后新 IP 不再记录，
// 避免异常流量下条目无界增长；已在跟踪中的 IP 不受影响。
const MaxEntries = 20000

// 客户端请求所属渠道的位掩码。一个 IP 可能同时经多个渠道访问，
// 因此用位掩码累积而非只保留最后一次渠道。
const (
	maskWeb uint8 = 1 << iota
	maskWebDAV
	maskOpenAPI
	maskMCP
	maskCLI
)

// channelOrder 渠道展开顺序，与操作记录页的渠道展示顺序保持一致。
var channelOrder = []struct {
	mask uint8
	name string
}{
	{maskWeb, models.ChannelWeb},
	{maskWebDAV, models.ChannelWebDAV},
	{maskOpenAPI, models.ChannelOpenAPI},
	{maskMCP, constants.ChannelMCP},
	{maskCLI, constants.ChannelCLI},
}

// channelMaskOf 把渠道标识转为位掩码；未知渠道返回 0。
func channelMaskOf(channel string) uint8 {
	switch channel {
	case models.ChannelWeb:
		return maskWeb
	case models.ChannelWebDAV:
		return maskWebDAV
	case models.ChannelOpenAPI:
		return maskOpenAPI
	case constants.ChannelMCP:
		return maskMCP
	case constants.ChannelCLI:
		return maskCLI
	}
	return 0
}

// channelNames 按固定顺序把位掩码展开为渠道名列表。
func channelNames(mask uint8) []string {
	if mask == 0 {
		return nil
	}
	out := make([]string, 0, len(channelOrder))
	for _, c := range channelOrder {
		if mask&c.mask != 0 {
			out = append(out, c.name)
		}
	}
	return out
}

// Entry 单个客户端 IP 的在线记录。
type Entry struct {
	IP           string
	FirstSeen    time.Time
	LastSeen     time.Time
	RequestCount int64
	UserAgent    string
	// Channels 该 IP 近期访问过的渠道位掩码（web/webdav/openapi/mcp/cli）。
	Channels uint8
}

// Snapshot 对外返回的在线 IP 条目。
type Snapshot struct {
	IP            string   `json:"ip"`
	FirstSeen     string   `json:"first_seen"`
	LastSeen      string   `json:"last_seen"`
	OnlineSeconds int64    `json:"online_seconds"`
	RequestCount  int64    `json:"request_count"`
	UserAgent     string   `json:"user_agent"`
	Channels      []string `json:"channels"`
}

// shard 一个分片的记录表。各分片独立加锁，请求之间不再全局串行。
type shard struct {
	mu      sync.RWMutex
	entries map[string]*Entry
}

// Tracker 记录各客户端 IP 的访问情况。
//
// 内部按 IP 哈希拆成 shardCount 个分片：Record 只锁对应分片，
// Snapshot 逐分片只读拷贝，释放锁后再格式化与排序，避免阻塞全站请求。
type Tracker struct {
	shards [shardCount]shard
	// total 当前条目总数，仅用于容量上限判断。
	total atomic.Int64
	// dropped 因超出容量上限而丢弃的新 IP 次数。
	dropped atomic.Int64
	// warnedDropped 上次告警时的 dropped 值，避免重复刷日志。
	warnedDropped atomic.Int64
}

// NewTracker 创建在线跟踪器。
func NewTracker() *Tracker {
	t := &Tracker{}
	for i := range t.shards {
		t.shards[i].entries = make(map[string]*Entry)
	}
	return t
}

// shardIndex 用 FNV-1a 32 位哈希把 IP 映射到分片。
// 手写内联哈希，避免每次请求构造 hash.Hash32 带来的分配。
func shardIndex(ip string) int {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	h := uint32(offset32)
	for i := 0; i < len(ip); i++ {
		h ^= uint32(ip[i])
		h *= prime32
	}
	return int(h & (shardCount - 1))
}

// Record 记录一次来自该 IP 的请求。now 由调用方传入以保证一致。
// channel 为该请求所属渠道（web/webdav/openapi/mcp/cli），空或未知渠道不影响在线判定。
func (t *Tracker) Record(ip, userAgent, channel string, now time.Time) {
	if ip == "" {
		return
	}
	mask := channelMaskOf(channel)
	s := &t.shards[shardIndex(ip)]
	s.mu.Lock()
	e, ok := s.entries[ip]
	if !ok {
		// 新 IP 需先原子占位，超出容量上限则直接丢弃，不阻塞请求。
		if !t.reserveSlot() {
			s.mu.Unlock()
			t.onDropped()
			return
		}
		e = &Entry{IP: ip, FirstSeen: now}
		s.entries[ip] = e
	}
	e.LastSeen = now
	e.RequestCount++
	e.Channels |= mask
	if userAgent != "" {
		e.UserAgent = userAgent
	}
	s.mu.Unlock()
}

// reserveSlot 以原子方式为新条目占位；已达上限时返回 false。
func (t *Tracker) reserveSlot() bool {
	for {
		cur := t.total.Load()
		if cur >= MaxEntries {
			return false
		}
		if t.total.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// onDropped 记录一次丢弃；首次超限时打一条警告，避免每条请求刷日志。
func (t *Tracker) onDropped() {
	if n := t.dropped.Add(1); n == 1 {
		utils.Warn("在线 IP 跟踪条目已达上限，新 IP 将被丢弃",
			utils.Int64("limit", MaxEntries),
			utils.Int64("dropped", n),
		)
	}
}

// copiedEntry 从分片拷贝出的条目值，用于锁外格式化与排序。
type copiedEntry struct {
	ip    string
	entry Entry
}

// Snapshot 返回当前在线（距上次请求未超过 IdleTimeout）的 IP 列表，
// 顺带清理超过 PruneAfter 的久未活动条目。按最近活动时间倒序排列。
//
// 先逐分片 RLock 拷贝条目值，全部释放锁后再格式化与排序；
// 过期清理在拷贝完成后按分片重新加写锁批量删除，绝不在 RLock 内写 map。
func (t *Tracker) Snapshot(now time.Time) []Snapshot {
	capacity := t.total.Load()
	if capacity < 0 {
		capacity = 0
	}
	entries := make([]copiedEntry, 0, int(capacity))

	// 第一遍：只读拷贝，不在持锁期间做任何写操作。
	var expired map[int][]string
	for i := range t.shards {
		s := &t.shards[i]
		s.mu.RLock()
		for ip, e := range s.entries {
			entries = append(entries, copiedEntry{ip: ip, entry: *e})
			if now.Sub(e.LastSeen) > PruneAfter {
				if expired == nil {
					expired = make(map[int][]string)
				}
				expired[i] = append(expired[i], ip)
			}
		}
		s.mu.RUnlock()
	}

	// 第二遍：释放读锁后，按分片加写锁批量删除过期条目。
	if expired != nil {
		t.prune(now, expired)
	}

	out := make([]Snapshot, 0, len(entries))
	for _, ce := range entries {
		e := &ce.entry
		if now.Sub(e.LastSeen) > IdleTimeout {
			continue
		}
		out = append(out, Snapshot{
			IP:            ce.ip,
			FirstSeen:     e.FirstSeen.Format(time.RFC3339),
			LastSeen:      e.LastSeen.Format(time.RFC3339),
			OnlineSeconds: int64(now.Sub(e.FirstSeen).Seconds()),
			RequestCount:  e.RequestCount,
			UserAgent:     e.UserAgent,
			Channels:      channelNames(e.Channels),
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].LastSeen > out[j].LastSeen
	})

	t.warnIfDropped()
	return out
}

// prune 删除拷贝阶段收集到的过期条目。
// 删除前在分片写锁内再次校验，避免误删拷贝期间已被 Record 重新激活的条目。
func (t *Tracker) prune(now time.Time, expired map[int][]string) {
	for idx, ips := range expired {
		s := &t.shards[idx]
		s.mu.Lock()
		for _, ip := range ips {
			e, ok := s.entries[ip]
			if !ok {
				continue
			}
			if now.Sub(e.LastSeen) > PruneAfter {
				delete(s.entries, ip)
				t.total.Add(-1)
			}
		}
		s.mu.Unlock()
	}
}

// warnIfDropped 当丢弃计数较上次告警增长时补一条警告（随快照刷新节流）。
func (t *Tracker) warnIfDropped() {
	d := t.dropped.Load()
	if d == 0 {
		return
	}
	if prev := t.warnedDropped.Swap(d); d > prev {
		utils.Warn("在线 IP 跟踪持续丢弃新 IP",
			utils.Int64("limit", MaxEntries),
			utils.Int64("dropped", d),
			utils.Int64("new_dropped", d-prev),
		)
	}
}

// Default 全局在线跟踪器，由监控中间件记录、管理端查询。
var Default = NewTracker()
