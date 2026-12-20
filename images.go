package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	acp "github.com/coder/acp-go-sdk"
)

type message struct {
	text   string
	images []string
}

// Leave room for base64 expansion inside the ACP transport's frame limit.
const maxImageBytes = 6 << 20

func (m message) blocks(dir string, supported bool) ([]acp.ContentBlock, error) {
	blocks := []acp.ContentBlock{acp.TextBlock(m.text)}
	if len(m.images) == 0 {
		return blocks, nil
	}
	if !supported {
		return nil, errors.New("agent does not advertise image prompts")
	}
	if len(m.images) > 4 {
		return nil, errors.New("at most four images per prompt")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	left := maxImageBytes
	for _, path := range m.images {
		if !filepath.IsLocal(path) {
			return nil, errors.New("images must be relative to the worker directory")
		}
		st, err := root.Stat(path)
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("image %q is not a readable local file", path)
		}
		if st.Size() > int64(left) {
			return nil, errors.New("images exceed 6 MiB total")
		}
		file, err := root.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(left+1)))
		file.Close()
		if err != nil {
			return nil, err
		}
		left -= len(data)
		if left < 0 {
			return nil, errors.New("images exceed 6 MiB total")
		}
		mime := http.DetectContentType(data)
		switch mime {
		case "image/png", "image/jpeg", "image/webp":
			blocks = append(blocks, acp.ImageBlock(base64.StdEncoding.EncodeToString(data), mime))
		default:
			return nil, fmt.Errorf("image %q must be PNG, JPEG or WebP", path)
		}
	}
	return blocks, nil
}
