package agy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
)

type askQuestionToolArgs struct {
	Questions []struct {
		Question      string   `json:"question"`
		Options       []string `json:"options"`
		IsMultiSelect bool     `json:"is_multi_select"`
	} `json:"questions"`
}

type elicitationParams struct {
	SessionID       string `json:"sessionId"`
	ToolCallID      string `json:"toolCallId"`
	Mode            string `json:"mode"`
	Message         string `json:"message"`
	RequestedSchema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	} `json:"requestedSchema"`
}

type parsedFormQuestion struct {
	Key      string
	Title    string
	HasOther bool
	Choices  []formChoice
}

type formChoice struct {
	Const string
	Title string
}

func elicitationDecline() map[string]any {
	return map[string]any{"action": "decline"}
}

func parseFormQuestions(params elicitationParams, toolArgs *askQuestionToolArgs) ([]parsedFormQuestion, error) {
	if params.Mode != "form" || params.RequestedSchema.Type != "object" || len(params.RequestedSchema.Properties) == 0 {
		return nil, executor.ErrUnshowableAsk
	}

	rawQ := map[int]json.RawMessage{}
	rawOther := map[int]json.RawMessage{}
	for key, raw := range params.RequestedSchema.Properties {
		if strings.HasPrefix(key, "q") && strings.HasSuffix(key, "_other") {
			numStr := strings.TrimSuffix(strings.TrimPrefix(key, "q"), "_other")
			n, err := strconv.Atoi(numStr)
			if err != nil || n <= 0 || strconv.Itoa(n) != numStr {
				return nil, executor.ErrUnshowableAsk
			}
			rawOther[n] = raw
			continue
		}
		if strings.HasPrefix(key, "q") {
			numStr := strings.TrimPrefix(key, "q")
			n, err := strconv.Atoi(numStr)
			if err != nil || n <= 0 || strconv.Itoa(n) != numStr {
				return nil, executor.ErrUnshowableAsk
			}
			rawQ[n] = raw
			continue
		}
		return nil, executor.ErrUnshowableAsk
	}

	if len(rawQ) == 0 {
		return nil, executor.ErrUnshowableAsk
	}
	for n := range rawOther {
		if _, ok := rawQ[n]; !ok {
			return nil, executor.ErrUnshowableAsk
		}
	}

	out := make([]parsedFormQuestion, 0, len(rawQ))
	for i := 1; i <= len(rawQ); i++ {
		raw, ok := rawQ[i]
		if !ok {
			return nil, executor.ErrUnshowableAsk
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, executor.ErrUnshowableAsk
		}
		for k := range fields {
			switch k {
			case "type", "title", "description", "oneOf":
			default:
				return nil, executor.ErrUnshowableAsk
			}
		}
		var typ, title string
		if json.Unmarshal(fields["type"], &typ) != nil || typ != "string" {
			return nil, executor.ErrUnshowableAsk
		}
		if json.Unmarshal(fields["title"], &title) != nil || strings.TrimSpace(title) == "" {
			return nil, executor.ErrUnshowableAsk
		}
		var choices []formChoice
		if rawOneOf, ok := fields["oneOf"]; ok {
			var items []map[string]json.RawMessage
			if json.Unmarshal(rawOneOf, &items) != nil || len(items) == 0 {
				return nil, executor.ErrUnshowableAsk
			}
			seenConst := map[string]bool{}
			seenTitle := map[string]bool{}
			for _, item := range items {
				if len(item) != 2 {
					return nil, executor.ErrUnshowableAsk
				}
				var c, t string
				if json.Unmarshal(item["const"], &c) != nil || json.Unmarshal(item["title"], &t) != nil {
					return nil, executor.ErrUnshowableAsk
				}
				if c == "" || strings.TrimSpace(t) == "" || seenConst[c] || seenTitle[t] {
					return nil, executor.ErrUnshowableAsk
				}
				seenConst[c] = true
				seenTitle[t] = true
				choices = append(choices, formChoice{Const: c, Title: t})
			}
		}

		hasOther := false
		if otherRaw, ok := rawOther[i]; ok {
			var otherFields map[string]json.RawMessage
			if json.Unmarshal(otherRaw, &otherFields) != nil || otherFields == nil {
				return nil, executor.ErrUnshowableAsk
			}
			for k := range otherFields {
				switch k {
				case "type", "title", "description":
				default:
					return nil, executor.ErrUnshowableAsk
				}
			}
			var otherType string
			if json.Unmarshal(otherFields["type"], &otherType) != nil || otherType != "string" {
				return nil, executor.ErrUnshowableAsk
			}
			hasOther = true
		}

		out = append(out, parsedFormQuestion{
			Key:      "q" + strconv.Itoa(i),
			Title:    title,
			HasOther: hasOther,
			Choices:  choices,
		})
	}

	// Cross-check against the matching ask_question tool call when present.
	if toolArgs != nil {
		if len(toolArgs.Questions) != len(out) {
			return nil, executor.ErrUnshowableAsk
		}
		for i, tq := range toolArgs.Questions {
			if tq.IsMultiSelect || tq.Question != out[i].Title {
				return nil, executor.ErrUnshowableAsk
			}
			wantOpts := make([]string, len(out[i].Choices))
			for j, ch := range out[i].Choices {
				wantOpts[j] = ch.Title
			}
			if !slices.Equal(tq.Options, wantOpts) {
				return nil, executor.ErrUnshowableAsk
			}
		}
	}
	return out, nil
}

func handleElicitation(
	ctx context.Context,
	attempt executor.Attempt,
	sessionID string,
	rawID json.RawMessage,
	rawParams json.RawMessage,
	inquiries *int,
	toolCalls map[string]*askQuestionToolArgs,
) (reply map[string]any, foreign bool, failReason string) {
	var params elicitationParams
	if json.Unmarshal(rawParams, &params) != nil {
		return elicitationDecline(), false, executor.UnshowableAsk
	}
	if params.SessionID != sessionID {
		return elicitationDecline(), true, ""
	}
	if attempt.Ask == nil {
		return elicitationDecline(), false, executor.QuestionsOff
	}
	*inquiries++
	if *inquiries > executor.MaxInquiriesPerAttempt {
		return elicitationDecline(), false, executor.UnshowableAsk
	}

	var toolArgs *askQuestionToolArgs
	if params.ToolCallID != "" {
		toolArgs = toolCalls[params.ToolCallID]
	}
	parsed, err := parseFormQuestions(params, toolArgs)
	if err != nil {
		return elicitationDecline(), false, executor.UnshowableAsk
	}

	questions := make([]executor.Question, len(parsed))
	for i, pq := range parsed {
		opts := make([]executor.QuestionOption, len(pq.Choices))
		for j, ch := range pq.Choices {
			opts[j] = executor.QuestionOption{Label: ch.Title}
		}
		questions[i] = executor.Question{
			Question: pq.Title,
			Options:  opts,
		}
	}
	inq := executor.Inquiry{
		RequestID: requestIDString(rawID),
		Questions: questions,
	}
	if executor.ValidateInquiry(inq) != nil {
		return elicitationDecline(), false, executor.UnshowableAsk
	}

	answers, err := attempt.Ask(ctx, inq)
	if err != nil {
		switch {
		case errors.Is(err, executor.ErrUnanswered):
			return elicitationDecline(), false, executor.Unanswered
		case errors.Is(err, executor.ErrUnshowableAsk):
			return elicitationDecline(), false, executor.UnshowableAsk
		case ctx.Err() != nil:
			return elicitationDecline(), false, ""
		default:
			return elicitationDecline(), false, executor.Unanswered
		}
	}
	if len(answers) != len(parsed) {
		return elicitationDecline(), false, executor.Unanswered
	}

	content := make(map[string]string, len(parsed))
	for i, pq := range parsed {
		ans := answers[i]
		matched := false
		for _, ch := range pq.Choices {
			if ans == ch.Title {
				content[pq.Key] = ch.Const
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if pq.HasOther {
			content[pq.Key+"_other"] = ans
		} else if len(pq.Choices) == 0 {
			content[pq.Key] = ans
		} else {
			return elicitationDecline(), false, executor.UnshowableAsk
		}
	}
	return map[string]any{"action": "accept", "content": content}, false, ""
}
