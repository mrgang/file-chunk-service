package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Client struct {
	config *Config
}

func NewClient(config *Config) *Client {
	return &Client{config: config}
}

func (c *Client) UploadFiles() error {
	if err := c.config.Validate(); err != nil {
		return err
	}

	filesDir := "./files"
	if _, err := os.Stat(filesDir); os.IsNotExist(err) {
		if err := os.MkdirAll(filesDir, 0755); err != nil {
			return err
		}
		return fmt.Errorf("please put your file into a files")
	}

	files, err := GetFilesInDirectory(filesDir)
	if err != nil {
		return err
	}

	var uploadErrors []error
	for _, file := range files {
		if err := c.uploadFile(file); err != nil {
			uploadErrors = append(uploadErrors, fmt.Errorf("%s: %w", file, err))
			continue
		}
	}

	return errors.Join(uploadErrors...)
}

func (c *Client) uploadFile(filePath string) error {
	if err := c.config.Validate(); err != nil {
		return err
	}
	if err := c.validateBaseURL(); err != nil {
		return err
	}

	fileMD5, err := CalculateFileMD5(filePath)
	if err != nil {
		return err
	}

	uploadedChunks, err := c.checkFile(fileMD5)
	if err != nil {
		return err
	}

	if uploadedChunks == nil {
		return nil
	}

	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	fileInfo, err := file.Stat()
	if err != nil {
		return err
	}

	totalChunks := 1
	if fileInfo.Size() > 0 {
		totalChunks = int((fileInfo.Size()-1)/c.config.ChunkSize + 1)
	}

	for i := 0; i < totalChunks; i++ {
		if c.isChunkUploaded(uploadedChunks, i) {
			continue
		}

		chunkData, err := c.readChunk(file, i)
		if err != nil {
			return err
		}

		if err := c.uploadChunk(fileMD5, i, totalChunks, chunkData); err != nil {
			return err
		}
	}

	uploadedChunks, err = c.checkFile(fileMD5)
	if err != nil {
		return err
	}
	if uploadedChunks == nil {
		return nil
	}
	for i := 0; i < totalChunks; i++ {
		if !c.isChunkUploaded(uploadedChunks, i) {
			return fmt.Errorf("server is missing chunk %d after upload", i)
		}
	}
	lastChunk, err := c.readChunk(file, totalChunks-1)
	if err != nil {
		return err
	}
	if err := c.uploadChunk(fileMD5, totalChunks-1, totalChunks, lastChunk); err != nil {
		return err
	}
	uploadedChunks, err = c.checkFile(fileMD5)
	if err != nil {
		return err
	}
	if uploadedChunks != nil {
		return fmt.Errorf("server did not finalize the uploaded file")
	}

	return nil
}

func (c *Client) checkFile(fileMD5 string) ([]int, error) {
	reqBody, err := json.Marshal(map[string]string{"file_md5": fileMD5})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, c.endpoint("/check"), bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("check failed with status code: %d", resp.StatusCode)
	}

	var response struct {
		Exists         bool  `json:"exists"`
		UploadedChunks []int `json:"uploaded_chunks"`
	}

	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}

	if response.Exists {
		return nil, nil
	}

	return response.UploadedChunks, nil
}

func (c *Client) isChunkUploaded(uploadedChunks []int, chunkIndex int) bool {
	for _, idx := range uploadedChunks {
		if idx == chunkIndex {
			return true
		}
	}
	return false
}

func (c *Client) readChunk(file *os.File, chunkIndex int) ([]byte, error) {
	offset := int64(chunkIndex) * c.config.ChunkSize

	_, err := file.Seek(offset, io.SeekStart)
	if err != nil {
		return nil, err
	}

	chunkData := make([]byte, int(c.config.ChunkSize))
	n, err := io.ReadFull(file, chunkData)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}

	return chunkData[:n], nil
}

func (c *Client) uploadChunk(fileMD5 string, chunkIndex, totalChunks int, chunkData []byte) error {
	req, err := http.NewRequest(http.MethodPost, c.endpoint("/upload"), bytes.NewReader(chunkData))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-File-MD5", fileMD5)
	req.Header.Set("X-Chunk-Index", strconv.Itoa(chunkIndex))
	req.Header.Set("X-Total-Chunks", strconv.Itoa(totalChunks))

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	_, err = io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upload failed with status code: %d", resp.StatusCode)
	}

	return nil
}

func (c *Client) endpoint(path string) string {
	return strings.TrimRight(c.config.ClientBaseURL, "/") +
		strings.TrimRight(c.config.ServerBasePath, "/") + path
}

func (c *Client) validateBaseURL() error {
	parsedURL, err := url.Parse(c.config.ClientBaseURL)
	if err != nil ||
		(parsedURL.Scheme != "http" && parsedURL.Scheme != "https") ||
		parsedURL.Host == "" ||
		parsedURL.RawQuery != "" ||
		parsedURL.Fragment != "" {
		return fmt.Errorf("client base URL must be a valid HTTP or HTTPS URL")
	}
	basePath := c.config.ServerBasePath
	if !strings.HasPrefix(basePath, "/") || strings.ContainsAny(basePath, "?#") || strings.Contains(basePath, "..") {
		return fmt.Errorf("server base path must be an absolute URL path without query or traversal segments")
	}
	return nil
}
