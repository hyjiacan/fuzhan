package appconfig

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 用户名 / 密码强度策略的默认值与上限。
// 默认值与改造前的硬编码行为保持一致：用户名 3-32 位、密码 8-128 位、
// 不强制字符类型组合，确保升级后既有注册流程不被拒绝。
const (
	DefaultUsernameMinLength = 3
	DefaultUsernameMaxLength = 32
	MaxUsernameLengthLimit   = 64
	DefaultPasswordMinLength = 8
	DefaultPasswordMaxLength = 128
	MaxPasswordLengthLimit   = 128
)

// 用户名允许的字符集：任何取值都不允许特殊符号（含空白）。
const (
	// UsernameCharsetAlnum 仅允许字母与数字
	UsernameCharsetAlnum = "alnum"
	// UsernameCharsetAlnumCJK 允许字母、数字与汉字（默认）
	UsernameCharsetAlnumCJK = "alnum_cjk"
)

// UsernamePolicyConfig 用户名策略（account.username_policy）。
// MinLength / MaxLength 为 0 时按默认值生效；Charset 为空时按 alnum_cjk 生效。
type UsernamePolicyConfig struct {
	MinLength int    `yaml:"min_length"`
	MaxLength int    `yaml:"max_length"`
	Charset   string `yaml:"charset"`
}

// PasswordPolicyConfig 密码强度策略（account.password_policy）。
// MinLength / MaxLength 为 0 时按默认值生效；字符类型要求默认全部关闭。
type PasswordPolicyConfig struct {
	MinLength        int  `yaml:"min_length"`
	MaxLength        int  `yaml:"max_length"`
	RequireUppercase bool `yaml:"require_uppercase,omitempty"`
	RequireLowercase bool `yaml:"require_lowercase,omitempty"`
	RequireDigit     bool `yaml:"require_digit,omitempty"`
	RequireSpecial   bool `yaml:"require_special,omitempty"`
	ForbidUsername   bool `yaml:"forbid_username,omitempty"`
}

// NormalizeUsernameCharset 归一化字符集取值：仅支持 alnum / alnum_cjk，
// 空值、旧版 any 与未知值统一回落 alnum_cjk（始终禁止特殊符号）。
func NormalizeUsernameCharset(charset string) string {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case UsernameCharsetAlnum:
		return UsernameCharsetAlnum
	default:
		return UsernameCharsetAlnumCJK
	}
}

// Effective 返回填充默认值后的用户名策略。
func (p UsernamePolicyConfig) Effective() UsernamePolicyConfig {
	if p.MinLength <= 0 {
		p.MinLength = DefaultUsernameMinLength
	}
	if p.MaxLength <= 0 {
		p.MaxLength = DefaultUsernameMaxLength
	}
	if p.MaxLength < p.MinLength {
		p.MaxLength = p.MinLength
	}
	p.Charset = NormalizeUsernameCharset(p.Charset)
	return p
}

// Effective 返回填充默认值后的密码强度策略。
func (p PasswordPolicyConfig) Effective() PasswordPolicyConfig {
	if p.MinLength <= 0 {
		p.MinLength = DefaultPasswordMinLength
	}
	if p.MaxLength <= 0 {
		p.MaxLength = DefaultPasswordMaxLength
	}
	if p.MaxLength < p.MinLength {
		p.MaxLength = p.MinLength
	}
	return p
}

// RangeError 校验用户名策略取值范围：返回空串表示合法，否则为可展示的错误提示。
func (p UsernamePolicyConfig) RangeError() string {
	if p.MinLength < 1 || p.MinLength > MaxUsernameLengthLimit {
		return fmt.Sprintf("用户名最小长度需在 1-%d 之间", MaxUsernameLengthLimit)
	}
	if p.MaxLength < p.MinLength || p.MaxLength > MaxUsernameLengthLimit {
		return fmt.Sprintf("用户名最大长度需在 %d-%d 之间", p.MinLength, MaxUsernameLengthLimit)
	}
	return ""
}

// RangeError 校验密码策略取值范围：返回空串表示合法，否则为可展示的错误提示。
func (p PasswordPolicyConfig) RangeError() string {
	if p.MinLength < 1 || p.MinLength > MaxPasswordLengthLimit {
		return fmt.Sprintf("密码最小长度需在 1-%d 之间", MaxPasswordLengthLimit)
	}
	if p.MaxLength < p.MinLength || p.MaxLength > MaxPasswordLengthLimit {
		return fmt.Sprintf("密码最大长度需在 %d-%d 之间", p.MinLength, MaxPasswordLengthLimit)
	}
	return ""
}

// Validate 按策略校验用户名：返回空串表示通过，否则为可展示的错误提示。
func (p UsernamePolicyConfig) Validate(username string) string {
	p = p.Effective()
	if username == "" {
		return "请输入用户名"
	}
	if strings.ContainsAny(username, " \t\r\n") {
		return "用户名不能包含空白字符"
	}
	n := utf8.RuneCountInString(username)
	if n < p.MinLength || n > p.MaxLength {
		return fmt.Sprintf("用户名长度需在 %d-%d 个字符之间", p.MinLength, p.MaxLength)
	}
	for _, r := range username {
		if unicode.Is(unicode.Han, r) {
			if p.Charset != UsernameCharsetAlnumCJK {
				return "用户名不允许包含汉字"
			}
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		// 任何字符集配置都不允许特殊符号（含下划线、连字符、点号等）
		if p.Charset == UsernameCharsetAlnumCJK {
			return "用户名不能包含特殊符号，仅允许字母、数字和汉字"
		}
		return "用户名不能包含特殊符号，仅允许字母和数字"
	}
	return ""
}

// Validate 按策略校验密码：返回空串表示通过，否则为可展示的错误提示。
// username 用于「密码不得包含用户名」规则，为空时跳过该规则。
func (p PasswordPolicyConfig) Validate(username, password string) string {
	p = p.Effective()
	if password == "" {
		return "请输入密码"
	}
	n := utf8.RuneCountInString(password)
	if n < p.MinLength || n > p.MaxLength {
		return fmt.Sprintf("密码长度需在 %d-%d 位之间", p.MinLength, p.MaxLength)
	}

	var hasUpper, hasLower, hasDigit, hasSpecial bool
	for _, r := range password {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			// 除大小写字母与数字外的字符（含空格）均视为特殊字符
			hasSpecial = true
		}
	}
	if p.RequireUppercase && !hasUpper {
		return "密码必须包含至少一个大写字母"
	}
	if p.RequireLowercase && !hasLower {
		return "密码必须包含至少一个小写字母"
	}
	if p.RequireDigit && !hasDigit {
		return "密码必须包含至少一个数字"
	}
	if p.RequireSpecial && !hasSpecial {
		return "密码必须包含至少一个特殊字符"
	}
	if p.ForbidUsername && username != "" {
		if strings.Contains(strings.ToLower(password), strings.ToLower(username)) {
			return "密码不能包含用户名"
		}
	}
	return ""
}

// Hint 生成用户名输入提示文案（供前端输入框下方展示）。
func (p UsernamePolicyConfig) Hint() string {
	p = p.Effective()
	hint := fmt.Sprintf("用户名长度 %d-%d 个字符，不能包含空格与特殊符号", p.MinLength, p.MaxLength)
	if p.Charset == UsernameCharsetAlnum {
		return hint + "，仅允许字母和数字"
	}
	return hint + "，仅允许字母、数字和汉字"
}

// Hint 生成密码输入提示文案（供前端输入框下方展示）。
func (p PasswordPolicyConfig) Hint() string {
	p = p.Effective()
	hint := fmt.Sprintf("密码长度 %d-%d 位", p.MinLength, p.MaxLength)
	var reqs []string
	if p.RequireUppercase {
		reqs = append(reqs, "大写字母")
	}
	if p.RequireLowercase {
		reqs = append(reqs, "小写字母")
	}
	if p.RequireDigit {
		reqs = append(reqs, "数字")
	}
	if p.RequireSpecial {
		reqs = append(reqs, "特殊字符")
	}
	if len(reqs) > 0 {
		hint += "，需包含" + strings.Join(reqs, "、")
	}
	if p.ForbidUsername {
		hint += "，且不能包含用户名"
	}
	return hint
}

// CurrentUsernamePolicy 返回当前生效的用户名策略（已填充默认值）。
func CurrentUsernamePolicy() UsernamePolicyConfig {
	return GetConfig().Account.UsernamePolicy.Effective()
}

// CurrentPasswordPolicy 返回当前生效的密码强度策略（已填充默认值）。
func CurrentPasswordPolicy() PasswordPolicyConfig {
	return GetConfig().Account.PasswordPolicy.Effective()
}

// ValidateUsername 按当前配置校验用户名。
func ValidateUsername(username string) string {
	return CurrentUsernamePolicy().Validate(username)
}

// ValidatePassword 按当前配置校验密码（username 用于「不得包含用户名」规则）。
func ValidatePassword(username, password string) string {
	return CurrentPasswordPolicy().Validate(username, password)
}
