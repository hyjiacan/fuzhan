package models

// GetRecentUploadsRequest 获取最近上传记录请求参数
type GetRecentUploadsRequest struct {
	Count int `form:"count" json:"count"`
}

// RenameFileRequest 重命名文件请求参数
type RenameFileRequest struct {
	Path    string `json:"path" binding:"required,max=1024"`
	NewName string `json:"new_name" binding:"required,max=255"`
}

// MoveFileRequest 移动文件请求参数
type MoveFileRequest struct {
	Path       string `json:"path" binding:"required,max=1024"`
	TargetPath string `json:"target_path" binding:"required,max=1024"`
}

// DeleteFileRequest 删除文件请求参数
type DeleteFileRequest struct {
	Path string `form:"path" json:"path" binding:"required,max=1024"`
}

// CreateDirectoriesRequest 批量创建目录请求参数（支持任意层级）
type CreateDirectoriesRequest struct {
	Paths []string `json:"paths" binding:"required,min=1,max=100"`
}

// CheckDirectoriesRequest 批量检查目录是否存在请求参数
type CheckDirectoriesRequest struct {
	Paths []string `json:"paths" binding:"required,min=1,max=100"`
}

// DirStatsRequest 批量统计目录子树内容请求参数（用于移动目录前提示影响范围）
type DirStatsRequest struct {
	Paths []string `json:"paths" binding:"required,min=1,max=500"`
}
