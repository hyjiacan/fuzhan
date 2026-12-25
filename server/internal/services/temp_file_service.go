package services

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"gorm.io/gorm"
)

// TempFileListResult 临时文件列表结果
type TempFileListResult struct {
	Files   []models.TempFileResponse `json:"files"`
	Subdirs []string                  `json:"subdirs"`
	Quota   models.TempQuotaInfo      `json:"quota"`
}

// TempFileService 临时文件服务
type TempFileService struct {
	db     *gorm.DB
	config TempServiceConfig
}

// TempServiceConfig 临时文件服务配置
type TempServiceConfig struct {
	Path              string
	Enabled           bool
	DefaultExpireDays int
	DeleteOnDownload  bool
	QuotaPerIP        int64
}

// NewTempFileService 创建临时文件服务实例
func NewTempFileService(db *gorm.DB, path string, defaultExpireDays int, deleteOnDownload bool, quotaPerIP int64) *TempFileService {
	return &TempFileService{
		db: db,
		config: TempServiceConfig{
			Path:              path,
			Enabled:           true,
			DefaultExpireDays: defaultExpireDays,
			DeleteOnDownload:  deleteOnDownload,
			QuotaPerIP:        quotaPerIP,
		},
	}
}

// NewTempFileServiceWithConfig 使用完整配置创建临时文件服务
func NewTempFileServiceWithConfig(db *gorm.DB, config TempServiceConfig) *TempFileService {
	return &TempFileService{
		db:     db,
		config: config,
	}
}

// GetQuotaUsage 获取指定 IP 的配额使用量
func (s *TempFileService) GetQuotaUsage(ip string) (int64, error) {
	var total int64
	err := s.db.Model(&models.TempFile{}).
		Where("client_ip = ? AND expired_at > ?", ip, utils.Now()).
		Select("COALESCE(SUM(file_size), 0)").
		Scan(&total).Error
	return total, err
}

// List 查询临时文件列表
func (s *TempFileService) List(ip string, downloadCode string, dirPath string) (*TempFileListResult, error) {
	var files []models.TempFile
	var subdirs []string

	if downloadCode != "" {
		err := s.db.Where("code = ? AND expired_at > ?", downloadCode, utils.Now()).
			Order("created_at DESC").
			Find(&files).Error
		if err != nil {
			return nil, fmt.Errorf("查询文件列表失败: %w", err)
		}
	} else {
		query := s.db.Where("client_ip = ? AND expired_at > ?", ip, utils.Now())
		if dirPath == "" || dirPath == "/" {
			query = query.Where("(dir = ? OR dir IS NULL)", "")
		} else {
			query = query.Where("dir = ?", dirPath)
		}
		if err := query.Order("created_at DESC").Find(&files).Error; err != nil {
			return nil, fmt.Errorf("查询文件列表失败: %w", err)
		}

		subdirs = s.listSubdirs(ip, dirPath)
	}

	// 计算配额
	var used int64
	if downloadCode == "" {
		used, _ = s.GetQuotaUsage(ip)
	}

	responses := make([]models.TempFileResponse, len(files))
	for i, f := range files {
		responses[i] = *f.ToResponse()
	}

	return &TempFileListResult{
		Files:   responses,
		Subdirs: subdirs,
		Quota: models.TempQuotaInfo{
			Used:  used,
			Limit: s.config.QuotaPerIP,
		},
	}, nil
}

// GetByCode 按访问码查询临时文件
func (s *TempFileService) GetByCode(code string) (*models.TempFile, error) {
	var tempFile models.TempFile
	err := s.db.Where("code = ?", code).First(&tempFile).Error
	if err != nil {
		return nil, err
	}
	return &tempFile, nil
}

// GetByCodeWithIP 按访问码查询，同时验证 IP
func (s *TempFileService) GetByCodeWithIP(code string, ip string) (*models.TempFile, error) {
	var tempFile models.TempFile
	err := s.db.Where("code = ? AND client_ip = ?", code, ip).First(&tempFile).Error
	if err != nil {
		return nil, err
	}
	return &tempFile, nil
}

// DownloadFile 获取下载文件路径（不处理流式传输，由 handler 负责）
func (s *TempFileService) DownloadFile(code string) (*models.TempFile, error) {
	tempFile, err := s.GetByCode(code)
	if err != nil {
		return nil, err
	}

	if utils.Now().After(tempFile.ExpiredAt) {
		return nil, fmt.Errorf("文件已过期")
	}

	if _, err := os.Stat(tempFile.FilePath); os.IsNotExist(err) {
		return nil, fmt.Errorf("文件不存在")
	}

	return tempFile, nil
}

// maxTempExtendDays 单次顺延/延期的有效期上限（天），与上传时可填写的有效期上限保持一致
const maxTempExtendDays = 365

// MarkDownloaded 标记文件已下载。
// 下载即删（文件级或全局）时只计数、不顺延；否则在该文件开启「下载后自动延期」时，
// 把过期时间按滑动窗口重算为「本次下载时间 + 该文件有效期天数」，只延长不缩短。
func (s *TempFileService) MarkDownloaded(tempFile *models.TempFile, deleteOnDownload bool) {
	now := utils.Now()
	autoDelete := tempFile.DeleteOnDownload || deleteOnDownload
	updates := map[string]interface{}{
		"download_count":   tempFile.DownloadCount + 1,
		"last_download_at": now,
	}
	if autoDelete {
		updates["downloaded"] = true
		s.db.Model(tempFile).Updates(updates)
		os.Remove(tempFile.FilePath)
		return
	}
	if expiredAt, ok := renewOnDownload(tempFile, now); ok {
		updates["expired_at"] = expiredAt
	}
	s.db.Model(tempFile).Updates(updates)
}

// renewOnDownload 计算下载顺延后的过期时间：滑动窗口 = 本次下载时间 + 该文件有效期天数。
// 文件未开启「下载后自动延期」时返回 false；顺延只延长不缩短（提前下载不会让文件更早过期）。
func renewOnDownload(tempFile *models.TempFile, now time.Time) (time.Time, bool) {
	if !tempFile.ExtendOnDownload {
		return time.Time{}, false
	}
	days := tempFile.ExpireDays
	if days <= 0 {
		return time.Time{}, false
	}
	extended := now.Add(time.Duration(clampTempExtendDays(days)) * 24 * time.Hour)
	if !extended.After(tempFile.ExpiredAt) {
		return time.Time{}, false
	}
	return extended, true
}

// clampTempExtendDays 收敛天数到 1~365
func clampTempExtendDays(days int) int {
	if days < 1 {
		return 1
	}
	if days > maxTempExtendDays {
		return maxTempExtendDays
	}
	return days
}

// ExtendExpiry 手动延期：仅上传者本人（同 IP）可操作，且只允许未过期的文件延期。
// 新过期时间 = max(now, 当前过期时间) + days，且不超过 now + 365 天（防止无限续期）。
func (s *TempFileService) ExtendExpiry(code, ip string, days int) (*models.TempFile, error) {
	tempFile, err := s.GetByCodeWithIP(code, ip)
	if err != nil {
		return nil, err
	}

	now := utils.Now()
	if now.After(tempFile.ExpiredAt) {
		return nil, fmt.Errorf("文件已过期，无法延期")
	}
	base := tempFile.ExpiredAt
	if base.Before(now) {
		base = now
	}
	expiredAt := base.Add(time.Duration(clampTempExtendDays(days)) * 24 * time.Hour)
	if limit := now.Add(maxTempExtendDays * 24 * time.Hour); expiredAt.After(limit) {
		expiredAt = limit
	}

	if err := s.db.Model(&models.TempFile{}).Where("id = ?", tempFile.ID).
		Update("expired_at", expiredAt).Error; err != nil {
		return nil, fmt.Errorf("延期失败: %w", err)
	}
	tempFile.ExpiredAt = expiredAt
	return tempFile, nil
}

// Delete 删除临时文件（含 IP 校验）
func (s *TempFileService) Delete(code string, ip string) error {
	tempFile, err := s.GetByCodeWithIP(code, ip)
	if err != nil {
		return fmt.Errorf("文件不存在或无权限删除")
	}

	if tempFile.FilePath != "" {
		os.Remove(tempFile.FilePath)
	}
	s.db.Delete(tempFile)

	return nil
}

// UpdateNotes 更新临时文件备注（仅上传者本人 IP 可改，按访问码定位）
func (s *TempFileService) UpdateNotes(code, ip, notes string) (*models.TempFile, error) {
	tempFile, err := s.GetByCodeWithIP(code, ip)
	if err != nil {
		return nil, err
	}

	if err := s.db.Model(&models.TempFile{}).Where("id = ?", tempFile.ID).Update("notes", notes).Error; err != nil {
		return nil, fmt.Errorf("保存备注失败: %w", err)
	}
	// 同步临时文件索引表备注（file_path 即访问码）；索引写入失败不影响主记录
	if err := s.db.Model(&models.FileRecordTemp{}).Where("file_path = ?", code).Update("notes", notes).Error; err != nil {
		utils.Warn("同步临时文件索引备注失败", utils.String("code", code), utils.Err(err))
	}

	tempFile.Notes = notes
	return tempFile, nil
}

// CleanupExpired 清理过期文件
func (s *TempFileService) CleanupExpired() (int, error) {
	var files []models.TempFile
	if err := s.db.Where("expired_at < ? AND downloaded = ?", utils.Now(), false).Find(&files).Error; err != nil {
		return 0, fmt.Errorf("查询过期文件失败: %w", err)
	}

	// 物理文件逐个删除：单个失败不阻断整批
	for _, f := range files {
		if f.FilePath != "" {
			if err := os.Remove(f.FilePath); err != nil {
				utils.Warn("删除过期文件失败", utils.String("path", f.FilePath), utils.Err(err))
			}
		}
	}

	// 数据库记录按批删除，避免逐条 DELETE 的写放大
	for i := 0; i < len(files); i += cleanupBatchSize {
		end := i + cleanupBatchSize
		if end > len(files) {
			end = len(files)
		}
		ids := make([]uint, 0, end-i)
		for _, f := range files[i:end] {
			ids = append(ids, f.ID)
		}
		if err := s.db.Where("id IN ?", ids).Delete(&models.TempFile{}).Error; err != nil {
			utils.Error("批量删除过期记录失败", utils.Int("count", len(ids)), utils.Err(err))
		}
	}

	return len(files), nil
}

// listSubdirs 获取指定路径下的子目录列表
func (s *TempFileService) listSubdirs(clientIP, parentDir string) []string {
	var allDirs []string
	if parentDir == "" || parentDir == "/" {
		s.db.Model(&models.TempFile{}).
			Where("client_ip = ? AND expired_at > ? AND dir != '' AND dir IS NOT NULL", clientIP, utils.Now()).
			Pluck("DISTINCT dir", &allDirs)
	} else {
		escapedDir := strings.ReplaceAll(strings.ReplaceAll(parentDir, "%", "\\%"), "_", "\\_")
		s.db.Model(&models.TempFile{}).
			Where("client_ip = ? AND expired_at > ? AND dir LIKE ? ESCAPE '\\'", clientIP, utils.Now(), escapedDir+"/%").
			Pluck("DISTINCT dir", &allDirs)
	}

	prefix := ""
	if parentDir != "" && parentDir != "/" {
		prefix = parentDir + "/"
	}

	seen := make(map[string]bool)
	var subdirs []string
	for _, d := range allDirs {
		if !strings.HasPrefix(d, prefix) {
			continue
		}
		rest := strings.TrimPrefix(d, prefix)
		if idx := strings.Index(rest, "/"); idx > 0 {
			rest = rest[:idx]
		}
		if rest != "" && !seen[rest] {
			seen[rest] = true
			subdirs = append(subdirs, rest)
		}
	}

	sort.Strings(subdirs)
	return subdirs
}
