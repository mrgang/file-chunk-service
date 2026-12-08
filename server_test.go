package main

import (
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestConfigValidateRejectsInvalidChunkSize(t *testing.T) {
	config := DefaultConfig()
	config.ChunkSize = 0
	if err := config.Validate(); err == nil {
		t.Fatal("expected invalid chunk size to be rejected")
	}

	config = DefaultConfig()
	if err := config.Validate(); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestLoadConfigRejectsInvalidChunkSize(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "my.ini")
	if err := os.WriteFile(configPath, []byte("[chunk]\nsize = not-a-number\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(configPath); err == nil {
		t.Fatal("expected invalid chunk.size to be rejected")
	}
}

func TestServerRejectsInvalidUploadMetadata(t *testing.T) {
	config := DefaultConfig()
	config.StoragePath = t.TempDir()
	config.ChunkSize = 4
	handler := NewServer(config).handler()
	validMD5 := fmt.Sprintf("%x", md5.Sum([]byte("data")))

	tests := []struct {
		name       string
		fileMD5    string
		index      int
		total      int
		body       string
		wantStatus int
	}{
		{name: "invalid hash", fileMD5: "../outside", index: 0, total: 1, body: "data", wantStatus: http.StatusBadRequest},
		{name: "negative index", fileMD5: validMD5, index: -1, total: 1, body: "data", wantStatus: http.StatusBadRequest},
		{name: "index outside total", fileMD5: validMD5, index: 1, total: 1, body: "data", wantStatus: http.StatusBadRequest},
		{name: "oversized chunk", fileMD5: validMD5, index: 0, total: 1, body: "large", wantStatus: http.StatusRequestEntityTooLarge},
		{name: "short non-final chunk", fileMD5: validMD5, index: 0, total: 2, body: "ab", wantStatus: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, config.ServerBasePath+"/upload", bytes.NewBufferString(tt.body))
			request.Header.Set("X-File-MD5", tt.fileMD5)
			request.Header.Set("X-Chunk-Index", strconv.Itoa(tt.index))
			request.Header.Set("X-Total-Chunks", strconv.Itoa(tt.total))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", response.Code, tt.wantStatus, response.Body.String())
			}
		})
	}
}

func TestClientUploadFileEndToEnd(t *testing.T) {
	storagePath := t.TempDir()
	serverConfig := DefaultConfig()
	serverConfig.StoragePath = storagePath
	serverConfig.ChunkSize = 4
	testServer := httptest.NewServer(NewServer(serverConfig).handler())
	defer testServer.Close()

	clientConfig := DefaultConfig()
	clientConfig.StoragePath = t.TempDir()
	clientConfig.ChunkSize = 4
	clientConfig.ClientBaseURL = testServer.URL
	client := NewClient(clientConfig)

	tests := []struct {
		name string
		data []byte
	}{
		{name: "multiple chunks", data: []byte("abcdefghij")},
		{name: "empty file", data: []byte{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sourcePath := filepath.Join(t.TempDir(), "source.bin")
			if err := os.WriteFile(sourcePath, tt.data, 0600); err != nil {
				t.Fatal(err)
			}
			if tt.name == "multiple chunks" {
				fileMD5 := fmt.Sprintf("%x", md5.Sum(tt.data))
				request, err := http.NewRequest(
					http.MethodPost,
					testServer.URL+serverConfig.ServerBasePath+"/upload",
					bytes.NewReader(tt.data[:4]),
				)
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("X-File-MD5", fileMD5)
				request.Header.Set("X-Chunk-Index", "0")
				request.Header.Set("X-Total-Chunks", "3")
				response, err := http.DefaultClient.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Fatalf("pre-upload status = %d, want %d", response.StatusCode, http.StatusOK)
				}
			}
			if err := client.uploadFile(sourcePath); err != nil {
				t.Fatalf("uploadFile() error = %v", err)
			}

			fileMD5 := fmt.Sprintf("%x", md5.Sum(tt.data))
			got, err := os.ReadFile(filepath.Join(storagePath, fileMD5))
			if err != nil {
				t.Fatalf("uploaded file not found: %v", err)
			}
			if !bytes.Equal(got, tt.data) {
				t.Fatalf("uploaded content = %q, want %q", got, tt.data)
			}

			requestBody, err := json.Marshal(map[string]string{"file_md5": fileMD5})
			if err != nil {
				t.Fatal(err)
			}
			response, err := http.Post(testServer.URL+serverConfig.ServerBasePath+"/check", "application/json", bytes.NewReader(requestBody))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var check CheckResponse
			if err := json.NewDecoder(response.Body).Decode(&check); err != nil {
				t.Fatal(err)
			}
			if !check.Exists {
				t.Fatal("check endpoint did not report completed upload")
			}
		})
	}
}

func TestServerDoesNotPublishFileWithWrongMD5(t *testing.T) {
	config := DefaultConfig()
	config.StoragePath = t.TempDir()
	config.ChunkSize = 4
	handler := NewServer(config).handler()
	wrongMD5 := fmt.Sprintf("%x", md5.Sum([]byte("other")))

	request := httptest.NewRequest(http.MethodPost, config.ServerBasePath+"/upload", bytes.NewBufferString("data"))
	request.Header.Set("X-File-MD5", wrongMD5)
	request.Header.Set("X-Chunk-Index", "0")
	request.Header.Set("X-Total-Chunks", "1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusInternalServerError)
	}
	if _, err := os.Stat(filepath.Join(config.StoragePath, wrongMD5)); !os.IsNotExist(err) {
		t.Fatalf("unexpected final file after integrity failure: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(config.StoragePath, wrongMD5+"_temp")); !os.IsNotExist(err) {
		t.Fatalf("chunks should be cleared so the client can retry: err = %v", err)
	}
}

func TestClientFinalizesChunksLeftBeforeMerge(t *testing.T) {
	storagePath := t.TempDir()
	data := []byte("abcdefgh")
	fileMD5 := fmt.Sprintf("%x", md5.Sum(data))
	tempDir := filepath.Join(storagePath, fileMD5+"_temp")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		t.Fatal(err)
	}
	for i, chunk := range [][]byte{data[:4], data[4:]} {
		chunkPath := filepath.Join(tempDir, fmt.Sprintf("chunk_%d", i))
		if err := os.WriteFile(chunkPath, chunk, 0644); err != nil {
			t.Fatal(err)
		}
	}

	serverConfig := DefaultConfig()
	serverConfig.StoragePath = storagePath
	serverConfig.ChunkSize = 4
	testServer := httptest.NewServer(NewServer(serverConfig).handler())
	defer testServer.Close()

	clientConfig := DefaultConfig()
	clientConfig.StoragePath = t.TempDir()
	clientConfig.ChunkSize = 4
	clientConfig.ClientBaseURL = testServer.URL
	sourcePath := filepath.Join(t.TempDir(), "source.bin")
	if err := os.WriteFile(sourcePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := NewClient(clientConfig).uploadFile(sourcePath); err != nil {
		t.Fatalf("uploadFile() error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(storagePath, fileMD5))
	if err != nil {
		t.Fatalf("file was not finalized: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("uploaded content = %q, want %q", got, data)
	}
}
