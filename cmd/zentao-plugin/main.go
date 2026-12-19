package main

import (
	"log"
	"os"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
	"github.com/NexusCube-Technology/nexuswork-plugin-zentao/internal/zentao"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := sdk.NewServer(zentao.Manifest())
	zentao.RegisterHandlers(srv)

	log.Printf("[zentao-plugin] 禅道协同插件服务启动，监听端口 :%s (version=%s)", port, zentao.PluginVersion)
	if err := srv.ListenAndServe(":" + port); err != nil {
		log.Fatalf("[zentao-plugin] 服务异常退出: %v", err)
	}
}
