package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"dst-admin-go/internal/luajit"
	"dst-admin-go/internal/model"
	pkgcontext "dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/idempotency"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/flpatch"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// V2Idempotency runs after authentication and cluster selection. Handlers
// still enforce which endpoints require a key (others use If-Match or are reads).
func V2Idempotency(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return
		}
		switch c.FullPath() {
		case "/api/v2/players/operations": // atomically claimed with the player job
			return
		case "/api/v2/lobby/servers", "/api/v2/lobby/servers/detail": // read-only POST
			return
		}
		key := strings.TrimSpace(c.GetHeader(idempotencyHeader))
		if key == "" {
			return
		}
		if len(key) > 128 {
			response.Abort(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "Idempotency-Key 过长"))
			return
		}
		if db == nil {
			response.Abort(c, apperrors.Internal("幂等存储不可用", nil))
			return
		}
		digest, err := writeDigest(c)
		if err != nil {
			response.Abort(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求内容无效或过大"))
			return
		}
		scope, internalKey := idempotency.ScopedKey(pkgcontext.GetClusterName(c), auth.GetUser(c), key)
		record := model.IdempotencyRecord{Key: internalKey, Scope: scope, Method: r.Method, Path: r.URL.Path,
			RequestHash: digest, ExpiresAt: time.Now().Add(idempotency.TTL)}
		previous, err := idempotency.Reserve(db.WithContext(r.Context()), &record)
		if err != nil {
			response.Abort(c, apperrors.Internal("登记幂等请求失败", err))
			return
		}
		if previous != nil {
			if previous.RequestHash != digest || previous.Status == 0 {
				response.Abort(c, apperrors.Conflict(apperrors.ERR_IDEMPOTENCY_CONFLICT, "幂等键已用于其他请求或请求正在处理中"))
				return
			}
			c.Header("Idempotent-Replayed", "true")
			c.Abort()
			c.Data(previous.Status, previous.ContentType, []byte(previous.ResponseBody))
			return
		}

		// Store the original pending snapshot before scheduling can change it.
		var acceptedJob uint
		c.Request = r.WithContext(jobs.WithReceipt(r.Context(), func(tx *gorm.DB, job *model.OperationJob) error {
			body, err := json.Marshal(response.Envelope{
				Code: http.StatusAccepted, Msg: "accepted", RequestID: pkgcontext.GetRequestID(c),
				Data: gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)},
			})
			if err != nil {
				return err
			}
			if err := idempotency.Complete(tx, record.ID, http.StatusAccepted, "application/json; charset=utf-8", string(body), job.ID); err != nil {
				return err
			}
			acceptedJob = job.ID
			return nil
		}))
		captured := &captureWriter{ResponseWriter: c.Writer}
		func() {
			defer func() { c.Writer = captured.ResponseWriter }()
			c.Writer = captured
			c.Next()
		}()
		contentType := c.Writer.Header().Get("Content-Type")
		if acceptedJob == 0 || captured.Status() != http.StatusAccepted {
			if err := idempotency.Complete(db, record.ID, captured.Status(), contentType, captured.body.String(), acceptedJob); err != nil {
				response.Abort(c, apperrors.Internal("保存幂等回执失败", err))
				return
			}
		}
		c.Data(captured.Status(), contentType, captured.body.Bytes())
	}
}

func writeDigest(c *gin.Context) (string, error) {
	r := c.Request
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n%s\n%s\n%s\n", r.Method, r.URL.EscapedPath(), r.URL.Query().Encode(), r.Header.Get("If-Match"), r.Header.Get("X-Content-SHA256"))
	var uploadLimit int64
	switch c.FullPath() {
	case "/api/v2/backups/upload":
		uploadLimit = backup.MaxBackupUploadSize
	case "/api/v2/luajit/packages":
		uploadLimit = luajit.MaxArchiveBytes + (1 << 20)
	case "/api/v2/fl-patch/install":
		uploadLimit = flpatch.MaxUpload + (1 << 20)
	}
	if uploadLimit > 0 {
		r.Body = http.MaxBytesReader(c.Writer, r.Body, uploadLimit)
		if err := multipartDigest(r, h); err != nil {
			return "", err
		}
	} else if r.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, r.Body, 16<<20))
		if err != nil {
			return "", err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.Write(body)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Parse once, using net/http's on-disk spill for large ZIPs. Multipart
// boundaries change on retries and are not part of the logical request.
func multipartDigest(r *http.Request, h hash.Hash) error {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return err
	}
	form := r.MultipartForm
	if err := json.NewEncoder(h).Encode(form.Value); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(form.File)) {
		for _, header := range form.File[name] {
			fmt.Fprintf(h, "%q:%q:%d:", name, header.Filename, header.Size)
			file, err := header.Open()
			if err != nil {
				return err
			}
			_, err = io.Copy(h, file)
			closeErr := file.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
	return nil
}
