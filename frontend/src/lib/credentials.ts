export const ACCOUNT_MIN = 3
export const ACCOUNT_MAX = 16
export const PASSWORD_MIN = 8
export const PASSWORD_MAX = 32

export const ACCOUNT_PLACEHOLDER = '输入账号'
export const PASSWORD_PLACEHOLDER = '输入密码'
export const ACCOUNT_HINT = `${ACCOUNT_MIN}-${ACCOUNT_MAX} 个字符，支持中文、字母、数字和符号`
export const PASSWORD_HINT = `${PASSWORD_MIN}-${PASSWORD_MAX} 位字母、数字或常见符号`

/** 按 Unicode 字符计数，支持中文、英文与符号。 */
function charLength(value: string): number {
  return Array.from(value).length
}

/** 校验注册/初始化新账号（支持中文，3-16 个字符，不含空格或控制字符）。 */
export function validateAccount(account: string): string {
  const value = account.trim()
  if (value.length === 0) {
    return '请输入账号'
  }
  const length = charLength(value)
  if (length < ACCOUNT_MIN || length > ACCOUNT_MAX) {
    return `账号需要 ${ACCOUNT_MIN}-${ACCOUNT_MAX} 个字符`
  }
  if (/[\s\u0000-\u001f\u007f]/.test(value)) {
    return '账号不能包含空格或特殊控制字符'
  }
  return ''
}

/** 校验登录账号（纯文本，非空且不含空格或控制字符）。 */
export function validateLoginAccount(account: string): string {
  const value = account.trim()
  if (value.length === 0) {
    return '请输入账号'
  }
  if (/[\s\u0000-\u001f\u007f]/.test(value)) {
    return '账号不能包含空格或特殊控制字符'
  }
  return ''
}

/** 校验密码（8-32 位可打印字符，不含空格）。 */
export function validatePassword(password: string): string {
  if (password.length === 0) {
    return '请输入密码'
  }
  if (!/^[\x21-\x7e]+$/.test(password)) {
    return '密码只能使用字母、数字和常见符号，不能包含空格'
  }
  if (password.length < PASSWORD_MIN || password.length > PASSWORD_MAX) {
    return `密码长度需要 ${PASSWORD_MIN}-${PASSWORD_MAX} 位`
  }
  return ''
}
