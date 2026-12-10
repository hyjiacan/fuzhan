import store from '@/store'

// 用户名/密码强度策略：以后端 /options 下发的 account.username_policy /
// account.password_policy 为准（未加载或缺失时使用与后端一致的默认值）。
// 后端同时按同一份策略校验，前端这里只负责生成输入提示并在提交前拦截。
const DEFAULT_USERNAME_POLICY = {
  min_length: 3,
  max_length: 32,
  charset: 'alnum_cjk',
  hint: ''
}

const DEFAULT_PASSWORD_POLICY = {
  min_length: 8,
  max_length: 128,
  require_uppercase: false,
  require_lowercase: false,
  require_digit: false,
  require_special: false,
  forbid_username: false,
  hint: ''
}

const CHARSET_LABELS = {
  alnum: '仅允许字母和数字',
  alnum_cjk: '仅允许字母、数字和汉字'
}
// getUsernamePolicy 返回当前生效的用户名策略（含默认值兜底）
export function getUsernamePolicy() {
  return { ...DEFAULT_USERNAME_POLICY, ...(store.state.config.usernamePolicy || {}) }
}

// getPasswordPolicy 返回当前生效的密码强度策略（含默认值兜底）
export function getPasswordPolicy() {
  return { ...DEFAULT_PASSWORD_POLICY, ...(store.state.config.passwordPolicy || {}) }
}

// 用户名输入提示文案：优先后端生成（与后端错误文案同源）
export function usernamePolicyHint() {
  const p = getUsernamePolicy()
  if (p.hint) return p.hint
  return `用户名长度 ${p.min_length}-${p.max_length} 个字符，不能包含空格与特殊符号，${CHARSET_LABELS[p.charset] || CHARSET_LABELS.alnum_cjk}`
}

// 密码输入提示文案：优先后端生成（与后端错误文案同源）
export function passwordPolicyHint() {
  const p = getPasswordPolicy()
  if (p.hint) return p.hint
  const reqs = []
  if (p.require_uppercase) reqs.push('大写字母')
  if (p.require_lowercase) reqs.push('小写字母')
  if (p.require_digit) reqs.push('数字')
  if (p.require_special) reqs.push('特殊字符')
  let hint = `密码长度 ${p.min_length}-${p.max_length} 位`
  if (reqs.length) hint += `，需包含${reqs.join('、')}`
  if (p.forbid_username) hint += '，且不能包含用户名'
  return hint
}

// validateUsername 按策略校验用户名：返回空串表示通过
export function validateUsername(value) {
  const p = getUsernamePolicy()
  const username = String(value || '')
  if (!username) return '请输入用户名'
  if (/[\s]/.test(username)) return '用户名不能包含空白字符'
  const len = [...username].length
  if (len < p.min_length || len > p.max_length) {
    return `用户名长度需在 ${p.min_length}-${p.max_length} 个字符之间`
  }
  const han = /\p{Script=Han}/u
  for (const ch of username) {
    if (han.test(ch)) {
      if (p.charset !== 'alnum_cjk') return '用户名不允许包含汉字'
      continue
    }
    if (/[A-Za-z0-9]/.test(ch)) continue
    // 任何字符集配置都不允许特殊符号（含下划线、连字符、点号等）
    return p.charset === 'alnum_cjk'
      ? '用户名不能包含特殊符号，仅允许字母、数字和汉字'
      : '用户名不能包含特殊符号，仅允许字母和数字'
  }
  return ''
}

// validatePassword 按策略校验密码：返回空串表示通过。
// username 用于「密码不得包含用户名」规则，未提供时跳过该规则。
export function validatePassword(value, username = '') {
  const p = getPasswordPolicy()
  const password = String(value || '')
  if (!password) return '请输入密码'
  const len = [...password].length
  if (len < p.min_length || len > p.max_length) {
    return `密码长度需在 ${p.min_length}-${p.max_length} 位之间`
  }
  if (p.require_uppercase && !/[A-Z]/.test(password)) return '密码必须包含至少一个大写字母'
  if (p.require_lowercase && !/[a-z]/.test(password)) return '密码必须包含至少一个小写字母'
  if (p.require_digit && !/[0-9]/.test(password)) return '密码必须包含至少一个数字'
  if (p.require_special && !/[^A-Za-z0-9]/.test(password)) return '密码必须包含至少一个特殊字符'
  if (p.forbid_username && username) {
    if (password.toLowerCase().includes(String(username).toLowerCase())) return '密码不能包含用户名'
  }
  return ''
}

// buildUsernameRules 生成 Element Plus 用户名校验规则
export function buildUsernameRules() {
  return [
    { required: true, message: '请输入用户名', trigger: 'blur' },
    {
      validator: (rule, value, callback) => {
        const msg = validateUsername(value)
        return msg ? callback(new Error(msg)) : callback()
      },
      trigger: 'blur'
    }
  ]
}

// buildPasswordRules 生成 Element Plus 密码校验规则。
// getUsername 用于「密码不得包含用户名」规则，可传 ref/reactive 的取值函数。
export function buildPasswordRules(getUsername = () => '') {
  return [
    { required: true, message: '请输入密码', trigger: 'blur' },
    {
      validator: (rule, value, callback) => {
        const msg = validatePassword(value, getUsername())
        return msg ? callback(new Error(msg)) : callback()
      },
      trigger: 'blur'
    }
  ]
}

// buildConfirmPasswordRules 生成确认密码校验规则
export function buildConfirmPasswordRules(getPassword) {
  return [
    { required: true, message: '请再次输入密码', trigger: 'blur' },
    {
      validator: (rule, value, callback) => {
        if (value !== getPassword()) return callback(new Error('两次输入的密码不一致'))
        return callback()
      },
      trigger: 'blur'
    }
  ]
}

// maxlength 便利取值：直接用于输入框，避免用户输入超过策略上限
export function usernameMaxLength() {
  return getUsernamePolicy().max_length
}

export function passwordMaxLength() {
  return getPasswordPolicy().max_length
}
