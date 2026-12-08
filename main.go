package main

import (
	"fmt"
	"os"
)

func main() {
	config, err := LoadConfig("my.ini")
	if err != nil {
		fmt.Printf("Warning: Failed to load config file: %v, using default config\n", err)
		config = DefaultConfig()
	}

	var runMode string
	if config.RunMode != "" {
		runMode = config.RunMode
	}
	if len(os.Args) > 1 {
		runMode = os.Args[1]
	}

	switch runMode {
	case "server":
		server := NewServer(config)
		if err := server.Start(); err != nil {
			fmt.Printf("Failed to start server: %v\n", err)
		}

	case "client":
		client := NewClient(config)
		if err := client.UploadFiles(); err != nil {
			fmt.Printf("Failed to upload files: %v\n", err)
		}

	default:
		fmt.Println("Invalid run mode. Usage: go run . [server|client]")
	}
}
