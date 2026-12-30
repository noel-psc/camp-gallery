package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"sweet-camp/internal/export"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

const maxArticleChars = 20000
const maxArticleBytes = maxArticleChars * 4

func stageArticle(stage, text, title string, studentID int64) (stagedWork, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > maxArticleChars {
		return stagedWork{}, errors.New("文章正文最多 20000 字，请精简后提交或上传 .docx")
	}
	filename := identity.Token() + ".txt"
	path := filepath.Join(stage, filename)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return stagedWork{}, err
	}
	_, err = file.WriteString(text)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return stagedWork{}, err
	}
	name := "我的文章.txt"
	if title != "" {
		name = export.Component(title) + ".txt"
	}
	hash := sha256.Sum256([]byte(text))
	return stagedWork{Work: individual.Work{StudentID: studentID, Filename: filename, OriginalName: name}, Path: path, Hash: hex.EncodeToString(hash[:])}, nil
}

func (a *App) articleText(ctx context.Context, prefix workPrefix, work individual.Work) string {
	if !validPreviewName(work.Filename) {
		return "文章暂时无法读取，请联系老师。"
	}
	key := prefix.key(workFile{name: work.Filename})
	var reader io.ReadCloser
	var err error
	if a.objects != nil {
		reader, err = a.objects.Get(ctx, key)
	} else {
		reader, err = a.files.Open(key)
	}
	if err != nil {
		return "文章暂时无法读取，请联系老师。"
	}
	defer reader.Close()
	text, err := io.ReadAll(io.LimitReader(reader, maxArticleBytes+1))
	if err != nil || len(text) > maxArticleBytes || !utf8.Valid(text) {
		return "文章暂时无法读取，请联系老师。"
	}
	return string(text)
}
