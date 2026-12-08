package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type Server struct {
	config *Config

	locksMu   sync.Mutex
	fileLocks map[string]*fileLock
}

type fileLock struct {
	mu   sync.Mutex
	refs int
}

func NewServer(config *Config) *Server {
	return &Server{config: config}
}

func (s *Server) Start() error {
	if err := s.config.Validate(); err != nil {
		return err
	}
	if !strings.HasPrefix(s.config.ServerBasePath, "/") {
		return fmt.Errorf("server base path must start with /")
	}
	if err := s.config.InitStorage(); err != nil {
		return err
	}

	serverAddr := ":" + s.config.ServerPort
	fmt.Printf("Server listening at http://localhost%s%s\n", serverAddr, strings.TrimRight(s.config.ServerBasePath, "/"))

	return http.ListenAndServe(serverAddr, s.handler())
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	basePath := strings.TrimRight(s.config.ServerBasePath, "/")
	mux.HandleFunc(basePath+"/upload", s.handleUpload)
	mux.HandleFunc(basePath+"/check", s.handleCheck)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Connection", "close")
	})
	return mux
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	fileMD5, err := canonicalFileMD5(r.Header.Get("X-File-MD5"))
	if err != nil {
		http.Error(w, "Invalid file MD5", http.StatusBadRequest)
		return
	}
	chunkIndex, err := strconv.Atoi(r.Header.Get("X-Chunk-Index"))
	if err != nil || chunkIndex < 0 {
		http.Error(w, "Invalid chunk index", http.StatusBadRequest)
		return
	}
	totalChunks, err := strconv.Atoi(r.Header.Get("X-Total-Chunks"))
	if err != nil || totalChunks < 1 || chunkIndex >= totalChunks {
		http.Error(w, "Invalid total chunks or chunk index", http.StatusBadRequest)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, s.config.ChunkSize)
	chunkData, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(w, "Chunk exceeds configured chunk size", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Failed to read chunk data", http.StatusBadRequest)
		}
		return
	}
	if (totalChunks > 1 && len(chunkData) == 0) ||
		(chunkIndex < totalChunks-1 && int64(len(chunkData)) != s.config.ChunkSize) {
		http.Error(w, "Invalid chunk size", http.StatusBadRequest)
		return
	}

	unlock := s.lockFile(fileMD5)
	defer unlock()

	tempDir := filepath.Join(s.config.StoragePath, fileMD5+"_temp")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		http.Error(w, "Failed to create temp directory", http.StatusInternalServerError)
		return
	}
	chunkPath := filepath.Join(tempDir, fmt.Sprintf("chunk_%d", chunkIndex))
	if err := saveChunkAtomically(tempDir, chunkPath, chunkData); err != nil {
		http.Error(w, "Failed to save chunk", http.StatusInternalServerError)
		return
	}

	if s.checkAllChunksUploaded(tempDir, totalChunks) {
		if err := s.mergeChunks(tempDir, fileMD5, totalChunks); err != nil {
			http.Error(w, "Failed to merge chunks", http.StatusInternalServerError)
			return
		}
		if err := os.RemoveAll(tempDir); err != nil {
			http.Error(w, "Failed to clean up uploaded chunks", http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"success"}`))
}

type CheckResponse struct {
	Exists         bool  `json:"exists"`
	UploadedChunks []int `json:"uploaded_chunks"`
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var req struct {
		FileMD5 string `json:"file_md5"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	fileMD5, err := canonicalFileMD5(req.FileMD5)
	if err != nil {
		http.Error(w, "Invalid file MD5", http.StatusBadRequest)
		return
	}

	targetFilePath := filepath.Join(s.config.StoragePath, fileMD5)
	if info, err := os.Stat(targetFilePath); err == nil && info.Mode().IsRegular() {
		writeCheckResponse(w, CheckResponse{Exists: true, UploadedChunks: []int{}})
		return
	} else if err != nil && !os.IsNotExist(err) {
		http.Error(w, "Failed to check stored file", http.StatusInternalServerError)
		return
	}

	tempDir := filepath.Join(s.config.StoragePath, fileMD5+"_temp")
	if _, err := os.Stat(tempDir); os.IsNotExist(err) {
		writeCheckResponse(w, CheckResponse{Exists: false, UploadedChunks: []int{}})
		return
	} else if err != nil {
		http.Error(w, "Failed to check temp directory", http.StatusInternalServerError)
		return
	}

	uploadedChunks, err := s.getUploadedChunks(tempDir)
	if err != nil {
		http.Error(w, "Failed to check uploaded chunks", http.StatusInternalServerError)
		return
	}
	writeCheckResponse(w, CheckResponse{Exists: false, UploadedChunks: uploadedChunks})
}

func writeCheckResponse(w http.ResponseWriter, response CheckResponse) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
	}
}

func canonicalFileMD5(value string) (string, error) {
	if len(value) != md5.Size*2 {
		return "", fmt.Errorf("MD5 must contain %d hexadecimal characters", md5.Size*2)
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", fmt.Errorf("invalid MD5: %w", err)
	}
	return strings.ToLower(value), nil
}

func (s *Server) checkAllChunksUploaded(tempDir string, totalChunks int) bool {
	chunks, err := s.getUploadedChunks(tempDir)
	if err != nil || len(chunks) != totalChunks {
		return false
	}
	for i, chunkIndex := range chunks {
		if i != chunkIndex {
			return false
		}
	}
	return true
}

func (s *Server) getUploadedChunks(tempDir string) ([]int, error) {
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		return nil, err
	}

	var chunks []int
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		chunkIndex, ok := parseChunkIndex(entry.Name())
		if ok {
			chunks = append(chunks, chunkIndex)
		}
	}
	sort.Ints(chunks)
	return chunks, nil
}

func parseChunkIndex(name string) (int, bool) {
	if !strings.HasPrefix(name, "chunk_") {
		return 0, false
	}
	index, err := strconv.Atoi(strings.TrimPrefix(name, "chunk_"))
	return index, err == nil && index >= 0
}

func saveChunkAtomically(tempDir, chunkPath string, chunkData []byte) error {
	tempFile, err := os.CreateTemp(tempDir, ".chunk-*")
	if err != nil {
		return err
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath)

	if _, err := tempFile.Write(chunkData); err != nil {
		tempFile.Close()
		return err
	}
	if err := tempFile.Chmod(0644); err != nil {
		tempFile.Close()
		return err
	}
	if err := tempFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, chunkPath); err != nil {
		if existing, readErr := os.ReadFile(chunkPath); readErr == nil && bytes.Equal(existing, chunkData) {
			return nil
		}
		return err
	}
	return nil
}

func (s *Server) mergeChunks(tempDir, fileMD5 string, totalChunks int) error {
	chunks, err := s.getUploadedChunks(tempDir)
	if err != nil {
		return err
	}
	if len(chunks) != totalChunks {
		return fmt.Errorf("expected %d chunks, found %d", totalChunks, len(chunks))
	}
	for i, chunkIndex := range chunks {
		if i != chunkIndex {
			return fmt.Errorf("missing chunk %d", i)
		}
	}

	targetFilePath := filepath.Join(s.config.StoragePath, fileMD5)
	targetFile, err := os.CreateTemp(s.config.StoragePath, ".upload-*")
	if err != nil {
		return err
	}
	tempFilePath := targetFile.Name()
	defer os.Remove(tempFilePath)

	checksum := md5.New()
	writer := io.MultiWriter(targetFile, checksum)
	for chunkIndex := 0; chunkIndex < totalChunks; chunkIndex++ {
		chunkPath := filepath.Join(tempDir, fmt.Sprintf("chunk_%d", chunkIndex))
		chunkFile, err := os.Open(chunkPath)
		if err != nil {
			targetFile.Close()
			return err
		}
		_, copyErr := io.Copy(writer, chunkFile)
		closeErr := chunkFile.Close()
		if copyErr != nil {
			targetFile.Close()
			return copyErr
		}
		if closeErr != nil {
			targetFile.Close()
			return closeErr
		}
	}
	if err := targetFile.Chmod(0644); err != nil {
		targetFile.Close()
		return err
	}
	if err := targetFile.Close(); err != nil {
		return err
	}
	if fmt.Sprintf("%x", checksum.Sum(nil)) != fileMD5 {
		if err := os.RemoveAll(tempDir); err != nil {
			return fmt.Errorf("merged file MD5 does not match and chunks could not be cleared: %w", err)
		}
		return fmt.Errorf("merged file MD5 does not match")
	}

	if info, err := os.Stat(targetFilePath); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("target path is not a regular file")
		}
		existingMD5, err := CalculateFileMD5(targetFilePath)
		if err != nil {
			return err
		}
		if existingMD5 == fileMD5 {
			return nil
		}
		return fmt.Errorf("target file exists with unexpected content")
	} else if !os.IsNotExist(err) {
		return err
	}

	return os.Rename(tempFilePath, targetFilePath)
}

func (s *Server) lockFile(fileMD5 string) func() {
	s.locksMu.Lock()
	if s.fileLocks == nil {
		s.fileLocks = make(map[string]*fileLock)
	}
	lock := s.fileLocks[fileMD5]
	if lock == nil {
		lock = &fileLock{}
		s.fileLocks[fileMD5] = lock
	}
	lock.refs++
	s.locksMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		s.locksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(s.fileLocks, fileMD5)
		}
		s.locksMu.Unlock()
	}
}
