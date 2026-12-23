package update

import (
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxExtractedBinaryBytes int64 = 256 << 20

func compressedAssetName(goos, goarch string) string {
	base := fmt.Sprintf("roscope-%s-%s", goos, goarch)
	if goos == "windows" {
		return base + ".zip"
	}
	return base + ".gz"
}

func downloadForRuntime(release Release, goos, goarch string) (Asset, Asset, error) {
	compressed := compressedAssetName(goos, goarch)
	if archive, ok := findAsset(release.Assets, compressed); ok {
		if checksum, ok := findAsset(release.Assets, compressed+".sha256"); ok {
			return archive, checksum, nil
		}
	}
	base := fmt.Sprintf("roscope-%s-%s", goos, goarch)
	if goos == "windows" {
		if raw, ok := findAsset(release.Assets, base+".exe"); ok {
			checksum, _ := findAsset(release.Assets, raw.Name+".sha256")
			return raw, checksum, nil
		}
	} else if raw, ok := findAsset(release.Assets, base); ok {
		checksum, _ := findAsset(release.Assets, raw.Name+".sha256")
		return raw, checksum, nil
	}
	return Asset{}, Asset{}, fmt.Errorf("release %s lacks a binary for %s/%s", release.Tag, goos, goarch)
}

func findAsset(assets []Asset, name string) (Asset, bool) {
	for _, asset := range assets {
		if asset.Name == name && asset.URL != "" {
			return asset, true
		}
	}
	return Asset{}, false
}

func extractReleaseBinary(assetPath, assetName, goos string) (string, error) {
	switch {
	case strings.HasSuffix(assetName, ".gz"):
		return extractGzipBinary(assetPath)
	case strings.HasSuffix(assetName, ".zip"):
		return extractZipBinary(assetPath, goos)
	default:
		return assetPath, nil
	}
}

func extractGzipBinary(path string) (string, error) {
	input, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer input.Close()
	reader, err := gzip.NewReader(input)
	if err != nil {
		return "", fmt.Errorf("open gzip archive: %w", err)
	}
	defer reader.Close()
	target := strings.TrimSuffix(path, ".gz") + ".extracted"
	if err := writeExtractedBinary(target, reader); err != nil {
		return "", fmt.Errorf("decompress gzip archive: %w", err)
	}
	return target, nil
}

func extractZipBinary(path, goos string) (string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("open zip archive: %w", err)
	}
	defer archive.Close()
	want := "roscope"
	if goos == "windows" {
		want = "roscope.exe"
	}
	if len(archive.File) != 1 || archive.File[0].Name != want || !archive.File[0].Mode().IsRegular() {
		return "", fmt.Errorf("zip archive must contain only %s", want)
	}
	entry := archive.File[0]
	if entry.UncompressedSize64 > uint64(maxExtractedBinaryBytes) {
		return "", fmt.Errorf("zip entry %s exceeds %d bytes", want, maxExtractedBinaryBytes)
	}
	reader, err := entry.Open()
	if err != nil {
		return "", fmt.Errorf("open zip entry %s: %w", want, err)
	}
	defer reader.Close()
	target := filepath.Join(filepath.Dir(path), want+".extracted")
	if err := writeExtractedBinary(target, reader); err != nil {
		return "", fmt.Errorf("decompress zip entry %s: %w", want, err)
	}
	return target, nil
}

func writeExtractedBinary(target string, reader io.Reader) error {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(file, io.LimitReader(reader, maxExtractedBinaryBytes+1))
	syncErr := file.Sync()
	closeErr := file.Close()
	switch {
	case copyErr != nil:
		return copyErr
	case written > maxExtractedBinaryBytes:
		return fmt.Errorf("decompressed binary exceeds %d bytes", maxExtractedBinaryBytes)
	case written == 0:
		return errors.New("archive contains an empty binary")
	case syncErr != nil:
		return syncErr
	default:
		return closeErr
	}
}
