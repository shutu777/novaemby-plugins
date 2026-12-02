package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxSkinManifest = 64 << 10

func readSourceManifest(plugin, skin string) (*manifest, []byte, error) {
	if skin == "" {
		return readManifest(plugin)
	}
	if plugin != "" {
		return nil, nil, errors.New("每次指定 -plugin 或 -skin 中的一项")
	}
	b, err := os.ReadFile(filepath.Join(skin, "skin.json"))
	if err != nil {
		return nil, nil, err
	}
	m, err := readSkinManifest(b)
	return m, b, err
}

func readSkinManifest(b []byte) (*manifest, error) {
	var m manifest
	if len(b) > maxSkinManifest || json.Unmarshal(b, &m) != nil ||
		!idRe.MatchString(m.ID) || m.ID == "builtin" || strings.TrimSpace(m.Name) == "" ||
		!semverRe.MatchString(m.Version) || !semverRe.MatchString(m.MinServerVersion) || m.Protocol != 1 {
		return nil, errors.New("skin.json 需要合法的 id、name、version、minServerVersion 和 protocol 1")
	}
	return &m, nil
}

func zipSkinManifest(files []*zip.File) (*manifest, error) {
	if len(files) != 1 || files[0].Name != "skin.json" || !files[0].Mode().IsRegular() || files[0].UncompressedSize64 > maxSkinManifest {
		return nil, errors.New("皮肤包的根目录必须仅有 skin.json")
	}
	r, err := files[0].Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxSkinManifest+1))
	if err != nil {
		return nil, err
	}
	return readSkinManifest(b)
}
