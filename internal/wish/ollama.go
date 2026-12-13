package wish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"data-recovery/internal/strictjson"
)

type suggestion struct {
	Kind     string   `json:"kind"`
	Keywords []string `json:"keywords"`
}

var localModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,95}$`)
var kinds = []string{"recover", "storage", "archive", "restore", "surface", "evidence", "clarify"}

func askLocal(ctx context.Context, text, model string) (suggestion, error) {
	// No provider URL, proxy settings, redirects, tools, chat history or local
	// metadata are accepted from a request. Cloud-backed model names are rejected.
	transport := &http.Transport{DisableKeepAlives: true}
	return ask(ctx, text, model, transport)
}

func ask(ctx context.Context, text, model string, transport http.RoundTripper) (suggestion, error) {
	var p suggestion
	if !localModel.MatchString(model) || strings.Contains(strings.ToLower(model), "cloud") {
		return p, errors.New("请选择已安装的本机模型，不能指定远程模型或 URL")
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"kind", "keywords"}, "properties": map[string]any{
		"kind":     map[string]any{"type": "string", "enum": kinds},
		"keywords": map[string]any{"type": "array", "maxItems": 8, "items": map[string]any{"type": "string", "maxLength": 64}},
	}}
	instruction := "只提议任务类型。recover 误删文件检索，storage 容量与扩容，archive 冷数据加密分片，restore 本地密文归档校验或还原，surface 只读验盘，evidence 导入原始记录和截图，其余、混合、否定、危险或含糊请求为 clarify。keywords 仅用于 recover，逐字提取原文文件名线索，其他为空数组。禁止命令、路径或理由。"
	b, err := json.Marshal(map[string]any{"model": model, "stream": false, "format": schema, "options": map[string]int{"temperature": 0, "num_predict": 256}, "messages": []map[string]string{{"role": "system", "content": instruction}, {"role": "user", "content": text}}})
	if err != nil {
		return p, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:11434/api/chat", bytes.NewReader(b))
	if err != nil {
		return p, err
	}
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return p, errors.New("本机 Ollama 请求失败，请检查服务和模型，或使用离线规则")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return p, fmt.Errorf("本机模型服务返回 HTTP %d，未执行操作", res.StatusCode)
	}
	var response struct {
		Done    bool   `json:"done"`
		Error   string `json:"error"`
		Message struct {
			Content string            `json:"content"`
			Tools   []json.RawMessage `json:"tool_calls"`
		} `json:"message"`
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &response) != nil || !response.Done || response.Error != "" || len(response.Message.Tools) > 0 {
		return p, errors.New("本机模型回复不完整或包含工具调用")
	}
	return decodeProposal(response.Message.Content, text)
}

func decodeProposal(raw, text string) (suggestion, error) {
	var p suggestion
	invalid := errors.New("模型提议包含不允许的字段、操作或输入中不存在的检索词")
	if !strictjson.Object([]byte(raw), map[string]any{"kind": &p.Kind, "keywords": &p.Keywords}) ||
		!slices.Contains(kinds, p.Kind) || p.Keywords == nil || len(p.Keywords) > 8 ||
		p.Kind != "recover" && len(p.Keywords) != 0 {
		return p, invalid
	}
	var filtered Plan
	for _, v := range p.Keywords {
		if !strings.Contains(text, v) || strings.TrimSpace(v) != v {
			return p, invalid
		}
		filtered.addKeyword(v)
	}
	if len(filtered.Keywords) != len(p.Keywords) {
		return p, invalid
	}
	return p, nil
}
