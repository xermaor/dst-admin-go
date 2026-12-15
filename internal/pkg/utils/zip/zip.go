package zip

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"dst-admin-go/internal/pkg/validate"
)

const (
	maxZipEntries          = 200000
	maxZipUncompressedSize = int64(4 << 30) // 4 GiB
)

func zipDir(dirPath string, zipWriter *zip.Writer, basePath string) error {
	fileInfos, err := os.ReadDir(dirPath)
	if err != nil {
		return err
	}

	for _, fileInfo := range fileInfos {
		path := filepath.Join(dirPath, fileInfo.Name())
		if fileInfo.IsDir() {
			err := zipDir(path, zipWriter, basePath)
			if err != nil {
				return err
			}
		} else {
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			relPath, err := filepath.Rel(basePath, path)
			if err != nil {
				file.Close()
				return err
			}
			zipEntry, err := zipWriter.Create(filepath.ToSlash(relPath))
			if err != nil {
				file.Close()
				return err
			}
			_, err = io.Copy(zipEntry, file)
			file.Close()
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func Zip(sourceDir, targetZip string) error {
	zipFile, err := os.Create(targetZip)
	if err != nil {
		return err
	}
	zipWriter := zip.NewWriter(zipFile)
	basePath := filepath.Dir(sourceDir)

	if err = zipDir(sourceDir, zipWriter, basePath); err != nil {
		zipWriter.Close()
		zipFile.Close()
		_ = os.Remove(targetZip)
		return err
	}
	if err = zipWriter.Close(); err != nil {
		zipFile.Close()
		_ = os.Remove(targetZip)
		return err
	}
	if err = zipFile.Close(); err != nil {
		_ = os.Remove(targetZip)
		return err
	}
	return nil
}

func safeZipEntry(file *zip.File) (string, error) {
	if file.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("压缩包不允许符号链接: %s", file.Name)
	}
	cleaned, err := validate.CleanZipEntry(file.Name)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, file.Name)
	}
	return cleaned, nil
}

func safeDestPath(destDir, cleanedName string) (string, error) {
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absDest, filepath.FromSlash(cleanedName))
	if target == absDest || !validate.PathWithin(absDest, target) {
		return "", fmt.Errorf("压缩包条目路径越界: %s", cleanedName)
	}
	return target, nil
}

func extractZipFile(file *zip.File, target string) error {
	if file.FileInfo().IsDir() {
		return os.MkdirAll(target, 0755)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	reader, err := file.Open()
	if err != nil {
		return err
	}
	writer, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, file.Mode().Perm())
	if err != nil {
		reader.Close()
		return err
	}
	_, copyErr := io.Copy(writer, reader)
	closeWriterErr := writer.Close()
	closeReaderErr := reader.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeWriterErr != nil {
		return closeWriterErr
	}
	return closeReaderErr
}

func checkZipLimits(reader *zip.Reader) error {
	if len(reader.File) > maxZipEntries {
		return errors.New("压缩包条目过多")
	}
	var total uint64
	for _, file := range reader.File {
		total += file.UncompressedSize64
		if total > uint64(maxZipUncompressedSize) {
			return errors.New("压缩包解压后体积过大")
		}
	}
	return nil
}

func Unzip(zipFile, destDir string) error {
	reader, err := zip.OpenReader(zipFile)
	if err != nil {
		return err
	}
	defer reader.Close()
	if err := checkZipLimits(&reader.Reader); err != nil {
		return err
	}

	for _, file := range reader.File {
		cleaned, err := safeZipEntry(file)
		if err != nil {
			return err
		}
		target, err := safeDestPath(destDir, cleaned)
		if err != nil {
			return err
		}
		if err := extractZipFile(file, target); err != nil {
			return err
		}
	}
	return nil
}

// Unzip3 extracts a DST cluster archive. The archive may contain a top-level
// cluster directory or place cluster.ini at its root.
func Unzip3(source, destination string) error {
	reader, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer reader.Close()
	if err := checkZipLimits(&reader.Reader); err != nil {
		return err
	}

	entries := make([]string, 0, len(reader.File))
	var clusterDir string
	for _, file := range reader.File {
		cleaned, err := safeZipEntry(file)
		if err != nil {
			return err
		}
		entries = append(entries, cleaned)
		if path.Base(cleaned) == "cluster.ini" && clusterDir == "" {
			dir := path.Dir(cleaned)
			if dir == "." {
				dir = ""
			}
			clusterDir = dir
		}
	}
	if clusterDir == "" && !hasClusterIni(entries) {
		return errors.New("压缩包中缺少 cluster.ini 文件")
	}

	absDest, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	for i, file := range reader.File {
		cleaned := entries[i]
		relativePath := cleaned
		if clusterDir != "" {
			if cleaned != clusterDir && !strings.HasPrefix(cleaned, clusterDir+"/") {
				return fmt.Errorf("压缩包包含集群目录之外的文件: %s", cleaned)
			}
			relativePath = strings.TrimPrefix(cleaned, clusterDir)
			relativePath = strings.TrimPrefix(relativePath, "/")
			if relativePath == "" {
				continue
			}
		}
		target := filepath.Join(absDest, filepath.FromSlash(relativePath))
		if target == absDest || !validate.PathWithin(absDest, target) {
			return fmt.Errorf("压缩包条目路径越界: %s", cleaned)
		}
		if err := extractZipFile(file, target); err != nil {
			return err
		}
	}
	return nil
}

func hasClusterIni(entries []string) bool {
	for _, name := range entries {
		if path.Base(name) == "cluster.ini" {
			return true
		}
	}
	return false
}

func Unzip2(zipFile, destDir, newName string) error {
	r, err := zip.OpenReader(zipFile)
	if err != nil {
		log.Println(err)
		return err
	}
	defer r.Close()
	if err := checkZipLimits(&r.Reader); err != nil {
		return err
	}

	for _, f := range r.File {
		cleaned, err := safeZipEntry(f)
		if err != nil {
			return err
		}
		if cleaned == "" {
			continue
		}
		parts := strings.Split(cleaned, "/")
		relativePath := ""
		if newName != "" && parts[0] == newName {
			parts = parts[1:]
			relativePath = strings.Join(parts, "/")
		} else {
			relativePath = cleaned
		}
		if relativePath == "" {
			continue
		}
		targetDir, err := validate.SafeJoin(destDir, newName)
		if err != nil {
			return err
		}
		absTarget, err := filepath.Abs(filepath.Join(targetDir, filepath.FromSlash(relativePath)))
		if err != nil {
			return err
		}
		absTargetDir, err := filepath.Abs(targetDir)
		if err != nil {
			return err
		}
		if absTarget == absTargetDir || !validate.PathWithin(absTargetDir, absTarget) {
			return fmt.Errorf("压缩包条目路径越界: %s", f.Name)
		}
		if err := extractZipFile(f, absTarget); err != nil {
			return err
		}
	}
	return nil
}
