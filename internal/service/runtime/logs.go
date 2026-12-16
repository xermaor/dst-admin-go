package runtime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
)

// WorldLogPath resolves a world's shard name and server_log.txt path.
func (s *Service) WorldLogPath(ctx context.Context, uuid string) (string, string, error) {
	cluster, lv, err := s.resolveWorld(ctx, uuid)
	if err != nil {
		return "", "", err
	}
	if s.resolver == nil {
		return "", "", apperrors.Internal("路径解析服务未初始化", nil)
	}
	if !validate.SafeName(lv.Uuid) {
		return "", "", apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "非法的世界 uuid")
	}
	return lv.Uuid, s.resolver.ServerLogPath(cluster, lv.Uuid), nil
}

// LogFile resolves a world's log path and verifies the file exists.
func (s *Service) LogFile(ctx context.Context, uuid string) (string, string, error) {
	levelName, path, err := s.WorldLogPath(ctx, uuid)
	if err != nil {
		return "", "", err
	}
	info, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		return "", "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "日志文件不存在")
	}
	if statErr != nil {
		return "", "", apperrors.Internal("读取日志文件信息失败", statErr)
	}
	if info.IsDir() {
		return "", "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "日志文件不存在")
	}
	return levelName, path, nil
}

// Logs returns the last lines of a world's server_log.txt.
func (s *Service) Logs(ctx context.Context, uuid string, lines int) (LogTailDTO, error) {
	_, path, err := s.WorldLogPath(ctx, uuid)
	if err != nil {
		return LogTailDTO{}, err
	}
	n := normalizeLogLines(lines, defaultLogLines)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LogTailDTO{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "日志文件不存在")
		}
		return LogTailDTO{}, apperrors.Internal("打开日志文件失败", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return LogTailDTO{}, apperrors.Internal("读取日志文件信息失败", err)
	}
	read, err := readLastLinesFromFile(f, info.Size(), n)
	if err != nil {
		return LogTailDTO{}, apperrors.Internal("读取日志文件失败", err)
	}
	updatedAt := info.ModTime().UTC()
	return LogTailDTO{
		WorldUUID:  uuid,
		Path:       path,
		Lines:      read,
		TotalBytes: info.Size(),
		UpdatedAt:  &updatedAt,
	}, nil
}

// FollowLogs emits the last initialLines lines and then tails appended complete
// lines until ctx is cancelled. It handles truncation and file rotation.
func (s *Service) FollowLogs(ctx context.Context, uuid string, initialLines int, emit func(line string) error) error {
	if emit == nil {
		return apperrors.Internal("日志回调不能为空", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, path, err := s.WorldLogPath(ctx, uuid)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return apperrors.NotFound(apperrors.ERR_NOT_FOUND, "日志文件不存在")
		}
		return apperrors.Internal("打开日志文件失败", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return apperrors.Internal("读取日志文件信息失败", err)
	}
	if initialLines > 0 {
		initial, readErr := readLastLinesFromFile(f, info.Size(), normalizeLogLines(initialLines, defaultLogLines))
		if readErr != nil {
			return apperrors.Internal("读取日志文件失败", readErr)
		}
		for _, line := range initial {
			if err := emit(line); err != nil {
				return err
			}
		}
	}

	offset := info.Size()
	currentInfo := info
	pending := make([]byte, 0, 4096)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return apperrors.Internal("定位日志文件失败", err)
	}

	interval := s.logPollInterval
	if interval <= 0 {
		interval = defaultLogPoll
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}

		latest, statErr := os.Stat(path)
		if statErr != nil {
			// The file may be temporarily absent during rotation; keep polling.
			continue
		}
		if currentInfo == nil || !os.SameFile(currentInfo, latest) {
			next, openErr := os.Open(path)
			if openErr != nil {
				continue
			}
			nextInfo, nextErr := next.Stat()
			if nextErr != nil {
				_ = next.Close()
				continue
			}
			_ = f.Close()
			f = next
			currentInfo = nextInfo
			offset = 0
			pending = pending[:0]
		}
		latest, statErr = f.Stat()
		if statErr != nil {
			continue
		}
		if latest.Size() < offset {
			offset = 0
			pending = pending[:0]
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				continue
			}
		}
		if latest.Size() <= offset {
			continue
		}

		buf := make([]byte, latest.Size()-offset)
		n, readErr := f.ReadAt(buf, offset)
		if n > 0 {
			offset += int64(n)
			pending = append(pending, buf[:n]...)
			for {
				idx := bytes.IndexByte(pending, '\n')
				if idx < 0 {
					break
				}
				line := strings.TrimSuffix(string(pending[:idx]), "\r")
				pending = pending[idx+1:]
				if err := emit(line); err != nil {
					return err
				}
			}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			// Transient read failure (for example rotation mid-read); retry.
			continue
		}
	}
}

func normalizeLogLines(lines, fallback int) int {
	if lines <= 0 {
		lines = fallback
	}
	if lines > maxLogLines {
		lines = maxLogLines
	}
	return lines
}

func readLastLinesFromFile(f *os.File, size int64, n int) ([]string, error) {
	if n <= 0 || size <= 0 {
		return []string{}, nil
	}
	const chunkSize int64 = 8192

	offset := size
	buf := make([]byte, 0)
	newlines := 0
	for offset > 0 && newlines < n+1 {
		readSize := chunkSize
		if offset < readSize {
			readSize = offset
		}
		offset -= readSize
		chunk := make([]byte, readSize)
		read, err := f.ReadAt(chunk, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if read > 0 {
			buf = append(chunk[:read], buf...)
			newlines = bytes.Count(buf, []byte{'\n'})
		}
	}

	text := string(buf)
	if strings.HasSuffix(text, "\n") {
		text = strings.TrimSuffix(text, "\n")
	}
	parts := strings.Split(text, "\n")
	if offset > 0 && len(parts) > 0 {
		// The first part is a partial line from before the read window.
		parts = parts[1:]
	}
	lines := make([]string, 0, len(parts))
	for _, part := range parts {
		lines = append(lines, strings.TrimSuffix(part, "\r"))
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if lines == nil {
		lines = []string{}
	}
	return lines, nil
}
