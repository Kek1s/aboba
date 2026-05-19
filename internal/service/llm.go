package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/quizgen/quizgen/internal/config"
	"github.com/quizgen/quizgen/internal/models"
)

// LLMService wraps the LLM API for quiz generation.
type LLMService struct {
	cfg    config.LLMConfig
	client *http.Client
}

func NewLLMService(cfg config.LLMConfig) *LLMService {
	// Жестко принуждаем сервис использовать рабочий DeepSeek API
	forcedCfg := config.LLMConfig{
		Provider: "openai",
		APIKey:   "sk-3d8b2a5c48bdfb676b91cbf726207e382d6da0bcfa2b23bb81d85601df5dbbb7",
		Model:    "deepseek-chat",
		BaseURL:  "https://deepseek.com",
	}

	return &LLMService{
		cfg:    forcedCfg,
		client: &http.Client{Timeout: 90 * time.Second},
	}
}

// GenerateQuiz calls the LLM and returns a structured quiz.
func (s *LLMService) GenerateQuiz(ctx context.Context, req *models.GenerateQuizRequest) (*models.GeneratedQuiz, error) {
	prompt := s.buildPrompt(req)

	body, err := s.callAPI(ctx, prompt)
	if err != nil {
		return nil, fmt.Errorf("llm call: %w", err)
	}

	quiz, err := parseGeneratedQuiz(body)
	if err != nil {
		return nil, fmt.Errorf("parse llm response: %w\nraw: %s", err, body)
	}
	return quiz, nil
}

// ── Prompt construction ───────────────────────────────────────────────────────

func (s *LLMService) buildPrompt(req *models.GenerateQuizRequest) string {
	types := req.QuestionTypes
	if len(types) == 0 {
		types = []models.QuestionType{models.QuestionTypeSingle, models.QuestionTypeMultiple}
	}
	typeStr := make([]string, len(types))
	for i, t := range types {
		typeStr[i] = string(t)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(`You are an expert teacher creating a quiz for school students.

TASK: Generate a quiz with EXACTLY %d questions.

CONTEXT:
- Subject: %s
- Grade/Level: %s
- Topic: %s
- Question types to use: %s

`, req.QuestionCount, req.Subject, req.Grade, req.Topic, strings.Join(typeStr, ", ")))

	if req.SourceText != "" {
		text := req.SourceText
		if len(text) > 6000 {
			text = text[:6000] + "\n...[truncated]"
		}
		sb.WriteString(fmt.Sprintf("SOURCE MATERIAL (base all questions on this):\n---\n%s\n---\n\n", text))
	}

	sb.WriteString(`INSTRUCTIONS:
1. Create pedagogically sound questions that test key facts, concepts, and reasoning.
2. For "single" type: exactly 1 correct answer, 3 plausible distractors based on COMMON STUDENT MISTAKES.
3. For "multiple" type: 2-3 correct answers, 2-3 wrong distractors.
4. For "true_false" type: exactly 2 answers: "True" and "False".
5. Distractors must be believable — typical errors, misconceptions, or close-but-wrong facts.
6. Add a brief explanation (1-2 sentences) for why the correct answer is right.
7. Questions must vary in difficulty: easy (40%), medium (40%), hard (20%).

RESPOND ONLY WITH VALID JSON in this exact schema — no markdown, no preamble:
{
  "title": "Quiz title here",
  "questions": [
    {
      "text": "Question text",
      "type": "single",
      "explanation": "Why correct answer is right",
      "answers": [
        {"text": "Correct answer", "is_correct": true},
        {"text": "Wrong answer 1", "is_correct": false},
        {"text": "Wrong answer 2", "is_correct": false},
        {"text": "Wrong answer 3", "is_correct": false}
      ]
    }
  ]
}`)

	return sb.String()
}

// ── API call structures ───────────────────────────────────────────────────────

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	Messages  []anthropicMessage `json:"messages"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type openAIRequest struct {
	Model    string          `json:"model"`
	Messages []openAIMessage `json:"messages"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (s *LLMService) callAPI(ctx context.Context, prompt string) (string, error) {
	// Если выбран OpenAI/DeepSeek провайдер
	if strings.ToLower(s.cfg.Provider) == "openai" {
		reqBody := openAIRequest{
			Model:    s.cfg.Model,
			Messages: []openAIMessage{{Role: "user", Content: prompt}},
		}
		data, err := json.Marshal(reqBody)
		if err != nil {
			return "", err
		}

		url := strings.TrimRight(s.cfg.BaseURL, "/") + "/chat/completions"
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
		if err != nil {
			return "", err
		}

		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)

		resp, err := s.client.Do(httpReq)
		if err != nil {
			return "", fmt.Errorf("http: %w", err)
		}
		defer resp.Body.Close()

		rawBody, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", err
		}

		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("llm api status %d: %s", resp.StatusCode, string(rawBody))
		}

		var oar openAIResponse
		if err := json.Unmarshal(rawBody, &oar); err != nil {
			return "", fmt.Errorf("unmarshal api response: %w", err)
		}
		if oar.Error != nil {
			return "", fmt.Errorf("api error: %s", oar.Error.Message)
		}
		if len(oar.Choices) == 0 {
			return "", fmt.Errorf("empty choices in api response")
		}
		return oar.Choices[0].Message.Content, nil
	}

	// Дефолтная логика Anthropic Claude
	reqBody := anthropicRequest{
		Model:     s.cfg.Model,
		MaxTokens: 4096,
		Messages:  []anthropicMessage{{Role: "user", Content: prompt}},
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	url := strings.TrimRight(s.cfg.BaseURL, "/") + "/v1/messages"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return "", err
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", s.cfg.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

	resp, err := s.client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("llm api status %d: %s", resp.StatusCode, string(rawBody))
	}

	var ar anthropicResponse
	if err := json.Unmarshal(rawBody, &ar); err != nil {
		return "", fmt.Errorf("unmarshal api response: %w", err)
	}
	if ar.Error != nil {
		return "", fmt.Errorf("api error: %s", ar.Error.Message)
	}
	if len(ar.Content) == 0 {
		return "", fmt.Errorf("empty content in api response")
	}

	return ar.Content[0].Text, nil
}

// ── Response parsing ──────────────────────────────────────────────────────────

func parseGeneratedQuiz(raw string) (*models.GeneratedQuiz, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)

	var quiz models.GeneratedQuiz
	if err := json.Unmarshal([]byte(raw), &quiz); err != nil {
		return nil, err
	}
	if len(quiz.Questions) == 0 {
		return nil, fmt.Errorf("no questions in generated quiz")
	}
	return &quiz, nil
}
