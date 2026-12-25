package executor

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestValidateInquiry(t *testing.T) {
	ok := Inquiry{
		RequestID: "req-1",
		Questions: []Question{
			{Question: "Pick a target", Header: "Target", Options: []QuestionOption{{Label: "staging", Description: "Staging env"}}},
		},
	}
	if err := ValidateInquiry(ok); err != nil {
		t.Fatalf("valid inquiry rejected: %v", err)
	}

	tooManyQ := make([]Question, MaxQuestionsPerInquiry+1)
	for i := range tooManyQ {
		tooManyQ[i] = Question{Question: fmt.Sprintf("Q%d", i)}
	}
	tooManyOpts := make([]QuestionOption, MaxOptionsPerQuestion+1)
	for i := range tooManyOpts {
		tooManyOpts[i] = QuestionOption{Label: fmt.Sprintf("O%d", i)}
	}

	for name, inq := range map[string]Inquiry{
		"empty list":       {RequestID: "r"},
		"too many Qs":      {RequestID: "r", Questions: tooManyQ},
		"too many options": {RequestID: "r", Questions: []Question{{Question: "Q", Options: tooManyOpts}}},
		"empty question":   {RequestID: "r", Questions: []Question{{Question: "   "}}},
		"duplicate Qs":     {RequestID: "r", Questions: []Question{{Question: "Same?"}, {Question: "Same?"}}},
		"empty opt label":  {RequestID: "r", Questions: []Question{{Question: "Q", Options: []QuestionOption{{Label: ""}}}}},
		"too much text":    {RequestID: "r", Questions: []Question{{Question: strings.Repeat("a", MaxInquiryTextBytes+1)}}},
		"nul byte":         {RequestID: "r", Questions: []Question{{Question: "Q\x00"}}},
		"invalid utf8":     {RequestID: "r", Questions: []Question{{Question: "Q\xff"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateInquiry(inq); !errors.Is(err, ErrUnshowableAsk) {
				t.Fatalf("%s: got %v, want ErrUnshowableAsk", name, err)
			}
		})
	}
}
