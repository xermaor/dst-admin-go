package runtime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"dst-admin-go/internal/pkg/utils/fileUtils"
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
	f, err := fileUtils.OpenSharedRead(path)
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
	return s.followLogs(ctx, uuid, initialLines, func(snapshot LogTailDTO) error {
		for _, line := range snapshot.Lines {
			if err := emit(line); err != nil {
				return err
			}
		}
		return nil
	}, emit)
}

// FollowLogsWithSnapshot emits one snapshot containing the last initialLines
// complete lines, then tails appended complete lines until ctx is cancelled.
// The snapshot and follow share one open file/cursor so no lines are duplicated
// or missed between them.
func (s *Service) FollowLogsWithSnapshot(ctx context.Context, uuid string, initialLines int, emitSnapshot func(snapshot LogTailDTO) error, emit func(line string) error) error {
	if emitSnapshot == nil {
		return apperrors.Internal("日志快照回调不能为空", nil)
	}
	if emit == nil {
		return apperrors.Internal("日志回调不能为空", nil)
	}
	return s.followLogs(ctx, uuid, initialLines, emitSnapshot, emit)
}

func (s *Service) followLogs(ctx context.Context, uuid string, initialLines int, emitSnapshot func(snapshot LogTailDTO) error, emit func(line string) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_, path, err := s.WorldLogPath(ctx, uuid)
	if err != nil {
		return err
	}
	f, err := fileUtils.OpenSharedRead(path)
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
	size := info.Size()
	initial := []string{}
	if initialLines > 0 {
		initial, err = readLastLinesFromFile(f, size, normalizeLogLines(initialLines, defaultLogLines))
		if err != nil {
			return apperrors.Internal("读取日志文件失败", err)
		}
	}
	offset := size
	if partialStart, partial := trailingPartialStart(f, size); partial {
		// Do not include an unfinished trailing line in the snapshot; tail from
		// its start so it is emitted exactly once when the newline arrives.
		offset = partialStart
		if len(initial) > 0 {
			initial = initial[:len(initial)-1]
		}
	}
	if initial == nil {
		initial = []string{}
	}
	updatedAt := info.ModTime().UTC()
	snapshot := LogTailDTO{
		WorldUUID:  uuid,
		Path:       path,
		Lines:      initial,
		TotalBytes: info.Size(),
		UpdatedAt:  &updatedAt,
	}
	if emitSnapshot != nil {
		if err := emitSnapshot(snapshot); err != nil {
			return err
		}
	}

	currentInfo := info
	pending := make([]byte, 0, 4096)
	tail := readTailBefore(f, offset)
	consume := func(data []byte) error {
		if len(data) == 0 {
			return nil
		}
		pending = append(pending, data...)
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
		return nil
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
			// Drain any remaining lines from the old file before switching.
			if oldInfo, oldErr := f.Stat(); oldErr == nil && oldInfo.Size() > offset {
				buf := make([]byte, oldInfo.Size()-offset)
				n, readErr := f.ReadAt(buf, offset)
				if n > 0 {
					offset += int64(n)
					if err := consume(buf[:n]); err != nil {
						return err
					}
				}
				if readErr != nil && !errors.Is(readErr, io.EOF) {
					continue
				}
			}
			if len(pending) > 0 {
				line := strings.TrimSuffix(string(pending), "\r")
				pending = pending[:0]
				if err := emit(line); err != nil {
					return err
				}
			}
			next, openErr := fileUtils.OpenSharedRead(path)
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
			tail = nil
		}
		latest, statErr = f.Stat()
		if statErr != nil {
			continue
		}
		if latest.Size() < offset {
			// Truncated in place.
			offset = 0
			pending = pending[:0]
			tail = nil
		}
		if offset > 0 && len(tail) > 0 {
			n := int64(len(tail))
			buf := make([]byte, n)
			read, readErr := f.ReadAt(buf, offset-n)
			if read != len(buf) || (readErr != nil && !errors.Is(readErr, io.EOF)) || !bytes.Equal(buf, tail) {
				// File content before offset changed (truncate + fast rewrite);
				// restart from the beginning.
				offset = 0
				pending = pending[:0]
				tail = nil
			}
		}
		if latest.Size() <= offset {
			continue
		}

		buf := make([]byte, latest.Size()-offset)
		n, readErr := f.ReadAt(buf, offset)
		if n > 0 {
			offset += int64(n)
			tail = appendLogTail(tail, buf[:n])
			if err := consume(buf[:n]); err != nil {
				return err
			}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			// Transient read failure (for example rotation mid-read); retry.
			continue
		}
	}
}

func trailingPartialStart(f *os.File, size int64) (int64, bool) {
	if size <= 0 {
		return 0, false
	}
	last := make([]byte, 1)
	n, err := f.ReadAt(last, size-1)
	if n != 1 || (err != nil && !errors.Is(err, io.EOF)) {
		return 0, false
	}
	if last[0] == '\n' {
		return 0, false
	}
	const chunkSize int64 = 8192
	end := size - 1
	for end > 0 {
		start := end - chunkSize
		if start < 0 {
			start = 0
		}
		buf := make([]byte, end-start)
		read, readErr := f.ReadAt(buf, start)
		if read > 0 {
			if idx := bytes.LastIndexByte(buf[:read], '\n'); idx >= 0 {
				return start + int64(idx) + 1, true
			}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return 0, false
		}
		end = start
	}
	return 0, true
}

const logTailWindow = 64

func readTailBefore(f *os.File, offset int64) []byte {
	n := int64(logTailWindow)
	if offset < n {
		n = offset
	}
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, offset-n)
	if read == 0 || (err != nil && !errors.Is(err, io.EOF)) {
		return nil
	}
	return buf[:read]
}

func appendLogTail(tail, chunk []byte) []byte {
	if len(chunk) >= logTailWindow {
		return append([]byte(nil), chunk[len(chunk)-logTailWindow:]...)
	}
	combined := make([]byte, 0, len(tail)+len(chunk))
	combined = append(combined, tail...)
	combined = append(combined, chunk...)
	if len(combined) > logTailWindow {
		combined = combined[len(combined)-logTailWindow:]
	}
	return combined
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
