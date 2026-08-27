package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

var (
	serverURL = "ws://localhost:8080/ws"
	baseHTTP  = "http://localhost:8080"
)

const (
	totalConns     = 500 // 目标连接数（会注册等量用户）
	heartbeatWait  = 60 * time.Second
	msgTestCount   = 1000
	rampUpInterval = 10 * time.Millisecond // 放宽间隔，减少注册压力

	mainUser     = "wang"
	mainPassword = "123456"
	receiverUser = "bench_receiver"
	receiverPass = "123456"
)

// init 支持通过环境变量 IM_SERVER 指定服务地址（默认 localhost:8080），便于容器内/跨机压测
func init() {
	if server := os.Getenv("IM_SERVER"); server != "" {
		serverURL = "ws://" + server + "/ws"
		baseHTTP = "http://" + server
	}
}

type Message struct {
	Type    string `json:"type"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Content string `json:"content,omitempty"`
}

func main() {
	fmt.Println("===== WebSocket 并发压测开始 =====")
	fmt.Printf("目标连接数: %d\n", totalConns)

	// 1. 预注册 500 个测试用户
	fmt.Println("[准备] 批量注册/获取测试用户...")
	users := make([]string, totalConns)
	for i := 0; i < totalConns; i++ {
		users[i] = fmt.Sprintf("bench_%d", i)
	}
	tokens := make([]string, totalConns)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 50) // 控制并发注册数

	for i, user := range users {
		wg.Add(1)
		go func(idx int, username string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			// 忽略注册冲突，用户可能已存在
			ensureUser(username, "test123")
			tok, err := getAuthToken(username, "test123")
			if err != nil {
				log.Printf("获取 %s 的token失败: %v", username, err)
				return
			}
			tokens[idx] = tok
		}(i, user)
	}
	wg.Wait()

	// 统计实际拿到 token 的数量
	validTokens := 0
	for _, t := range tokens {
		if t != "" {
			validTokens++
		}
	}
	fmt.Printf("[准备] 成功获取Token数: %d\n", validTokens)

	// 2. 确保延迟测试的专用账号存在
	ensureUser(mainUser, mainPassword)
	ensureUser(receiverUser, receiverPass)
	senderToken, _ := getAuthToken(mainUser, mainPassword)
	receiverToken, _ := getAuthToken(receiverUser, receiverPass)

	// ========== 统计指标 ==========
	var (
		connSuccess   int64
		connFail      int64
		heartbeatFail int64 // 真正的异常断开数
	)

	u, _ := url.Parse(serverURL)

	// ========== 阶段一：建立连接 ==========
	fmt.Println("\n[阶段一] 建立 WebSocket 连接...")
	startTime := time.Now()
	conns := make([]*websocket.Conn, totalConns)
	var connMu sync.Mutex

	for i := 0; i < totalConns; i++ {
		if tokens[i] == "" {
			atomic.AddInt64(&connFail, 1)
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			reqURL := fmt.Sprintf("%s://%s%s?user=%s&token=%s",
				u.Scheme, u.Host, u.Path, users[idx], tokens[idx])
			conn, _, err := websocket.DefaultDialer.Dial(reqURL, nil)
			if err != nil {
				atomic.AddInt64(&connFail, 1)
				return
			}
			atomic.AddInt64(&connSuccess, 1)
			connMu.Lock()
			conns[idx] = conn
			connMu.Unlock()
			time.Sleep(rampUpInterval)
		}(i)
	}
	wg.Wait()
	connectDuration := time.Since(startTime)
	fmt.Printf("连接建立完成，耗时: %v\n", connectDuration)
	fmt.Printf("成功: %d, 失败: %d\n", connSuccess, connFail)

	// ========== 阶段二：心跳稳定性测试 ==========
	fmt.Printf("\n[阶段二] 心跳保活测试(持续 %v)...\n", heartbeatWait)
	heartbeatStart := time.Now()
	var heartbeatWg sync.WaitGroup

	// 用于标记是否测试结束，避免把主动关闭误判为异常
	doneCh := make(chan struct{})

	for i, conn := range conns {
		if conn == nil {
			continue
		}
		heartbeatWg.Add(1)
		go func(idx int, c *websocket.Conn) {
			defer heartbeatWg.Done()
			// 每20秒发送一个自定义心跳，防止空闲断开
			ticker := time.NewTicker(20 * time.Second)
			defer ticker.Stop()

			go func() {
				for range ticker.C {
					if err := c.WriteMessage(websocket.PingMessage, nil); err != nil {
						return
					}
				}
			}()

			for {
				_, _, err := c.ReadMessage()
				if err != nil {
					// 测试结束后主动关闭连接是正常的，不计入异常
					select {
					case <-doneCh:
						return
					default:
					}
					// 其他情况为真正的连接断开
					atomic.AddInt64(&heartbeatFail, 1)
					return
				}
			}
		}(i, conn)
	}

	time.Sleep(heartbeatWait)
	close(doneCh) // 通知所有goroutine测试已结束
	heartbeatDuration := time.Since(heartbeatStart)

	// 清理连接
	for _, conn := range conns {
		if conn != nil {
			conn.Close()
		}
	}
	heartbeatWg.Wait()

	fmt.Printf("心跳测试完成，持续时长: %v\n", heartbeatDuration)
	fmt.Printf("连接异常/断开数: %d\n", heartbeatFail)

	// ========== 阶段三：端到端延迟测试 ==========
	fmt.Printf("\n[阶段三] 端到端消息延迟测试(%d条消息)...\n", msgTestCount)

	senderURL := fmt.Sprintf("%s://%s%s?user=%s&token=%s",
		u.Scheme, u.Host, u.Path, mainUser, senderToken)
	receiverURL := fmt.Sprintf("%s://%s%s?user=%s&token=%s",
		u.Scheme, u.Host, u.Path, receiverUser, receiverToken)

	sender, _, err := websocket.DefaultDialer.Dial(senderURL, nil)
	if err != nil {
		log.Fatalf("发送方连接失败: %v", err)
	}
	defer sender.Close()

	receiver, _, err := websocket.DefaultDialer.Dial(receiverURL, nil)
	if err != nil {
		log.Fatalf("接收方连接失败: %v", err)
	}
	defer receiver.Close()

	// 用于记录每条消息的发送时间（微秒）
	sendTimes := sync.Map{}

	// 接收方 goroutine
	var (
		latencySamples int64
		totalLatency   int64
		minLatency     int64 = 1<<63 - 1
		maxLatency     int64 = 0
	)
	done := make(chan struct{})
	go func() {
		for i := 0; i < msgTestCount; i++ {
			_, msgBytes, err := receiver.ReadMessage()
			if err != nil {
				log.Printf("接收消息失败: %v", err)
				continue
			}
			// 从内容中提取序号（benchmark_msg_0）
			var msg Message
			json.Unmarshal(msgBytes, &msg)
			var seq int
			fmt.Sscanf(msg.Content, "benchmark_msg_%d", &seq)
			if sentMicro, ok := sendTimes.Load(seq); ok {
				receiveMicro := time.Now().UnixMicro()
				latency := receiveMicro - sentMicro.(int64)
				atomic.AddInt64(&totalLatency, latency)
				atomic.AddInt64(&latencySamples, 1)
				// 更新极值
				for {
					old := atomic.LoadInt64(&minLatency)
					if latency >= old || atomic.CompareAndSwapInt64(&minLatency, old, latency) {
						break
					}
				}
				for {
					old := atomic.LoadInt64(&maxLatency)
					if latency <= old || atomic.CompareAndSwapInt64(&maxLatency, old, latency) {
						break
					}
				}
			}
		}
		close(done)
	}()

	// 发送方
	for i := 0; i < msgTestCount; i++ {
		msg := Message{
			Type:    "chat",
			From:    mainUser,
			To:      receiverUser,
			Content: fmt.Sprintf("benchmark_msg_%d", i),
		}
		msgBytes, _ := json.Marshal(msg)
		sendTimes.Store(i, time.Now().UnixMicro())
		sender.WriteMessage(websocket.TextMessage, msgBytes)
		time.Sleep(10 * time.Millisecond)
	}
	<-done

	avgLatency := float64(totalLatency) / float64(latencySamples) / 1000.0
	minLat := float64(minLatency) / 1000.0
	maxLat := float64(maxLatency) / 1000.0

	// ========== 结果汇总 ==========
	fmt.Println("\n==========================BENCHMARK==========================")
	fmt.Printf("目标并发用户数:                  %d\n", totalConns)
	fmt.Printf("成功建立连接数:                  %d (%.1f%%)\n", connSuccess, float64(connSuccess)/float64(totalConns)*100)
	fmt.Printf("连接建立总耗时:                  %v\n", connectDuration)
	fmt.Printf("心跳测试时长:                    %v\n", heartbeatWait)
	fmt.Printf("连接异常/断开数:                 %d\n", heartbeatFail)
	fmt.Printf("延迟测试消息数:                  %d\n", latencySamples)
	fmt.Printf("端到端平均延迟:                  %.2f ms\n", avgLatency)
	fmt.Printf("端到端最小延迟:                  %.2f ms\n", minLat)
	fmt.Printf("端到端最大延迟:                  %.2f ms\n", maxLat)
	fmt.Println("============================================================")
}

// ---- 辅助函数 ----
func ensureUser(username, password string) error {
	resp, err := http.Post(baseHTTP+"/register", "application/json",
		strings.NewReader(fmt.Sprintf(`{"username":"%s","password":"%s"}`, username, password)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return nil // 用户已存在
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("注册失败 %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

func getAuthToken(username, password string) (string, error) {
	resp, err := http.Post(baseHTTP+"/login", "application/json",
		strings.NewReader(fmt.Sprintf(`{"username":"%s","password":"%s"}`, username, password)))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("登录失败 %d: %s", resp.StatusCode, string(body))
	}
	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	token, ok := result["token"].(string)
	if !ok {
		return "", fmt.Errorf("无token字段")
	}
	return token, nil
}
