package drive

import (
	"context"
	"net/http"
	"time"
)

// FileItem is the unified cloud file/directory model across Cookie & future OpenAPI backends.
type FileItem struct {
	ID          string    `json:"file_id"`
	ParentID    string    `json:"parent_id"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	IsDirectory bool      `json:"is_directory"`
	PickCode    string    `json:"pick_code"`
	Sha1        string    `json:"sha1,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
}

// FileDetail holds metadata + ancestor chain for a file or folder.
type FileDetail struct {
	FileID      string   `json:"file_id"`
	FileName    string   `json:"file_name"`
	PickCode    string   `json:"pick_code"`
	IsDirectory bool     `json:"is_directory"`
	FileCount   int      `json:"file_count"`
	FolderCount int      `json:"folder_count"`
	Paths       []string `json:"paths"`
}

// FolderNode represents a directory tree node used for full library sync.
type FolderNode struct {
	CID      string        `json:"cid"`
	Name     string        `json:"name"`
	Children []*FolderNode `json:"children,omitempty"`
}

// OfflineTask is the normalized 115 offline download task model.
type OfflineTask struct {
	InfoHash      string  `json:"info_hash"`
	Name          string  `json:"name"`
	Size          int64   `json:"size"`
	URL           string  `json:"url"`
	Status        int     `json:"status"`
	DisplayStatus string  `json:"display_status"`
	StatusText    string  `json:"status_text"`
	Percent       float64 `json:"percentDone"`
	FileID        string  `json:"file_id"`
	WPPathID      string  `json:"wp_path_id"`
}

// IsFinished reports whether the offline task completed successfully.
func (t OfflineTask) IsFinished() bool {
	return t.Status == 2 || t.Status == 11 || t.DisplayStatus == "finished"
}

// IsFailed reports whether the offline task failed.
func (t OfflineTask) IsFailed() bool {
	return t.Status == -1 || t.Status == 3 || t.Status == 9 || t.DisplayStatus == "failed"
}

// OfflineListResult wraps a single page of offline tasks plus quota metadata.
type OfflineListResult struct {
	Tasks     []OfflineTask `json:"tasks"`
	Total     int64         `json:"total"`
	Count     int64         `json:"count"`
	Page      int64         `json:"page"`
	PageCount int64         `json:"page_count"`
	Quota     int64         `json:"quota"`
}

// DownloadResult contains a direct CDN URL and headers bound to the requested User-Agent.
type DownloadResult struct {
	URL            string      `json:"url"`
	FileName       string      `json:"file_name"`
	FileSize       int64       `json:"file_size"`
	PickCode       string      `json:"pick_code"`
	Headers        http.Header `json:"-"`
	RequiresCookie bool        `json:"requires_cookie"`
}

// AuthStatus describes the current 115 session health.
type AuthStatus struct {
	LoggedIn  bool   `json:"loggedIn"`
	Mode      string `json:"mode"` // "cookie" (future: "openapi")
	App       string `json:"app"`  // e.g. "tv", "qandroid", "web"
	UserID    int64  `json:"userId"`
	UserName  string `json:"userName"`
	VIP       int    `json:"vip"`
	Quota     int64  `json:"quota"`
	LastError string `json:"lastError,omitempty"`
}

// QRSessionState represents an active QR code login session.
type QRSessionState struct {
	SessionID   string `json:"sessionId"`
	App         string `json:"app"`
	QRContent   string `json:"qrContent"`
	QRImageData string `json:"qrImageData"` // data:image/png;base64,...
	Status      string `json:"status"`      // waiting | scanned | allowed | canceled | expired
	Message     string `json:"message"`
}

// DriveClient defines the minimal, clean cloud storage contract.
// CookieClient implements it today; a future OpenAPIClient can drop in seamlessly.
type DriveClient interface {
	Mode() string
	IsLoggedIn() bool
	AuthStatus(ctx context.Context) AuthStatus
	SetCookie(ctx context.Context, cookie string, app string) (AuthStatus, error)
	Logout() error

	StartQRCode(ctx context.Context, app string) (*QRSessionState, error)
	PollQRCode(ctx context.Context, sessionID string) (*QRSessionState, *AuthStatus, error)

	FindFolderByPath(ctx context.Context, path string) (string, error)
	CreateFolderPath(ctx context.Context, parentID, relPath string) (string, error)
	ListFiles(ctx context.Context, cid string) ([]FileItem, error)
	ListAllFiles(ctx context.Context, cid string) ([]FileItem, error)
	GetFolderTree(ctx context.Context, cid string, depth int) (*FolderNode, error)
	GetFileDetail(ctx context.Context, fileID string) (*FileDetail, error)

	AddOfflineDownload(ctx context.Context, magnetOrURL, saveDirID string) (string, error)
	ListOfflineTasks(ctx context.Context, page int) (*OfflineListResult, error)
	DeleteOfflineTask(ctx context.Context, infoHash string, deleteSourceFiles bool) error

	MoveFiles(ctx context.Context, fileIDs []string, toCID string) error
	RenameFile(ctx context.Context, fileID, newName string) error
	BatchRename(ctx context.Context, renames map[string]string) error
	DeleteFiles(ctx context.Context, fileIDs []string, parentID string) error
	UploadFile(ctx context.Context, dirID, fileName string, data []byte) error

	GetDownloadURL(ctx context.Context, pickCode, userAgent string) (*DownloadResult, error)
}
