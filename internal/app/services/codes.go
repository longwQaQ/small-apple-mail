package services

import (
	"regexp"
	"strings"
)

type CodeCandidate struct {
	Code       string
	Rule       string
	Confidence float64
}

const codeLabel = `(?:验证码|校验码|动态码|\botp\b|\bone[- ]time password\b|\b(?:verification|security|temporary|one[- ]time|login|sign[- ]in|account|your)\s+(?:pass)?code\b)`

var (
	// 单独的 Code 只在行首作为标签，避免把产品名、邮编等当成验证提示。
	contextualCode = regexp.MustCompile(`(?im)(?:` + codeLabel + `|^[ \t]*code\b|\b(?:verification|security|temporary|one[- ]time)\s*[:：])` +
		`[】）)\]]?(?:\s+(?:is|to continue))?[\s:：是为(（【\[-]{0,12}([0-9]{4,8})(?:$|[^0-9a-z_/-])`)
	codeBeforeLabel = regexp.MustCompile(`(?i)(?:^|[^a-z0-9#_-])([0-9]{4,8})[ \t]*` +
		`(?:(?:is (?:your (?:[a-z0-9.-]+ )?)?|是(?:您|你)?的?)?` + codeLabel + `|完成登录)`)
	codeSubject  = regexp.MustCompile(`(?i)(?:` + codeLabel + `|^code\b)`)
	isolatedCode = regexp.MustCompile(`^[（(\[【]?([0-9]{4,8})[）)\]】]?$`)
)

func ExtractCode(subject, body string) CodeCandidate {
	subject, body = strings.TrimSpace(subject), strings.TrimSpace(body)
	// 两个字段独立匹配，避免标题中的提示词与正文开头的年份拼成验证码。
	for _, field := range []string{subject, body} {
		text := messageURL.ReplaceAllString(field, " ")
		for _, pattern := range []*regexp.Regexp{contextualCode, codeBeforeLabel} {
			if match := pattern.FindStringSubmatch(text); match != nil {
				return CodeCandidate{Code: match[1], Rule: "contextual_numeric", Confidence: .95}
			}
		}
	}
	if codeSubject.MatchString(subject) {
		firstLine, _, _ := strings.Cut(body, "\n")
		if match := isolatedCode.FindStringSubmatch(strings.TrimSpace(firstLine)); match != nil {
			return CodeCandidate{Code: match[1], Rule: "contextual_numeric", Confidence: .95}
		}
	}
	// 无验证语境时，仅接受标题或正文整体就是六位数字的邮件。
	for _, field := range []string{subject, body} {
		if match := isolatedCode.FindStringSubmatch(field); match != nil && len(match[1]) == 6 {
			return CodeCandidate{Code: match[1], Rule: "isolated_six_digit", Confidence: .72}
		}
	}
	return CodeCandidate{}
}
