package services

import "testing"

func TestExtractCode(t *testing.T) {
	tests := []struct{ subject, body, want string }{
		{"Your verification code", "Code: 246810", "246810"},
		{"登录验证码 7733", "", "7733"},
		{"Newsletter", "Order 123456789", ""},
		{"Newsletter", `.title{mso-style-textfill-fill-gradientfill-stoplist:'0 \#FFFFFF 0 100000\,100000 \#FFFFFF 0 100000'} Try Pro`, ""},
		{"Newsletter", "Join 100000 customers. Try Pro today.", ""},
		{"Your order", "Order 123456, postal code: 100000", ""},
		{"Product update", "Example Code 100000 downloads", ""},
		{"Updates", "https://example.com/orders/123456", ""},
		{"Login", "Verification code: 123456789", ""},
		{"Login", "Verification code: 123456ABC", ""},
		{"Newsletter", "Text color code: #100000", ""},
		{"Account", "Verification: 0123", "0123"},
		{"Account", "Your account code is 035246", "035246"},
		{"Account", "OTP: 000012", "000012"},
		{"Your OTP", "2026/12/30 Your OTP has expired.", ""},
		{"Your OTP", "2026/12/30 12:00 Your verification code is 654321.", "654321"},
		{"Your verification code", "0192", "0192"},
		{"Your verification code", "123456\nExpires in 5 minutes.", "123456"},
		{"登录", "【验证码】654321，5 分钟内有效。", "654321"},
		{"Sign in", "Your one-time passcode is 123456.", "123456"},
		{"Sign in", "Your one-time password (OTP) is 123456.", "123456"},
		{"Account", "Security code: 12345678", "12345678"},
		{"100000", "Do not share this code.", "100000"},
		{"Your verification code", "Your code is 100000", "100000"},
		{"登录验证码", "参考订单 123456，验证码为 00123456", "00123456"},
		{"Sign in", "654321 is your verification code", "654321"},
		{"Sign in", "0192 is your verification code", "0192"},
		{"Account", "123456 is your Example verification code", "123456"},
		{"登录", "00123456 是您的验证码", "00123456"},
		{"Account", "123456789 is your verification code", ""},
		{"Receipt", "Order 123456", ""},
		{"Account", "Your order 123456. Your code is 234567", "234567"},
		{"Account", "Your verification code to continue: 245678", "245678"},
		{"ChatGPT Business admin update: slides, data plugin, and chrome extension", ".links-000000-underline a { color: #000000; text-decoration: underline; }", ""},
		{"Your verification code", "Your code is 000000", "000000"},
		{"Newsletter", "Text color: #123456; reference ABC654321DEF", ""},
		{"", "123456", "123456"},
		{"登录", "(654321)", "654321"},
		{"登录", "123456是您的验证码，请勿泄露", "123456"},
		{"登录", "请使用123456完成登录", "123456"},
		{"登录", "请访问https://example.com，验证码：123456", "123456"},
		{"登录", "请访问https://example.com/path?token=654321。验证码：123456", "123456"},
		{"登录", "https://claude.ai/magic-link#synthetic-123456:example==", ""},
	}
	for _, tt := range tests {
		if got := ExtractCode(tt.subject, tt.body); got.Code != tt.want {
			t.Errorf("ExtractCode(%q,%q)=%q want %q", tt.subject, tt.body, got.Code, tt.want)
		}
	}
}
