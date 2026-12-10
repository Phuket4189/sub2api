import type { PlatformStatus } from './platformOperations'

const zh = {
  title: 'Platform 登录与 Admin Key', login: '登录 Platform', create: '创建 Admin Key', refresh: '刷新 Platform 状态',
  hint: 'Platform 登录用于平台组织管理；ChatGPT OAuth 是独立授权，原有授权与推送入口保持独立。',
  pending: '正在提交…', loading: '正在读取 Platform 状态…', unavailable: '先登录 Platform，并确认当前组织的 Owner 权限。',
  unknown: '尚未查询', failure: '请求未完成，请刷新状态核对结果。', uncertain: '创建结果待核对。请先到平台确认结果，避免重复创建。',
  cancelled: '已请求取消，状态轮询已停止。', closeHint: '关闭面板会停止状态轮询；正在进行的任务请用“取消任务”终止。',
  cancel: '取消任务', org: '组织 ID', role: '组织角色', keyName: 'Admin Key 名称',
  verifyEmail: '邮箱验证码', verifyTotp: '本次登录验证码', verifyHint: '输入此账号本次登录要求的验证码；提交后立即清空。',
  submitCode: '提交验证码', codeError: '请输入有效验证码。',
  createHint: '填写与已验证会话完全一致的组织 ID，并指定密钥名称。密钥名称使用 1–64 个英文字母、数字、空格、点、下划线或连字符，以字母或数字开头。此操作会在该组织创建一把 Admin Key，结果加密保存。',
  confirm: '确认创建组织 Admin Key', abort: '取消创建', review: '确认组织及名称',
  mismatch: '组织 ID 须与当前已验证组织完全一致。',
  owner: '组织 Owner 权限已确认', owned: '已记录 Admin Key', formError: '请填写组织 ID 和有效的密钥名称。',
  challenge: '服务器登录会话遇到网站验证，本次自动登录尚未完成。'
}
const en: typeof zh = {
  title: 'Platform login and Admin Key', login: 'Log in to Platform', create: 'Create Admin Key', refresh: 'Refresh Platform status',
  hint: 'Platform login manages platform organizations. ChatGPT OAuth is a separate authorization; its authorization and publishing controls remain separate.',
  pending: 'Submitting…', loading: 'Reading Platform status…', unavailable: 'Log in to Platform and confirm organization Owner access first.',
  unknown: 'Not queried', failure: 'The request did not finish. Refresh status to check its result.', uncertain: 'Key creation outcome is unknown. Check the platform result before any new creation.',
  cancelled: 'Cancellation requested; status polling stopped.', closeHint: 'Closing this panel stops polling. Use Cancel task to stop an active job.',
  cancel: 'Cancel task', org: 'Organization ID', role: 'Organization role', keyName: 'Admin Key name',
  verifyEmail: 'Email verification code', verifyTotp: 'Current sign-in code', verifyHint: 'Enter the verification code requested for this account sign-in. It is cleared immediately on submission.',
  submitCode: 'Submit code', codeError: 'Enter a valid verification code.',
  createHint: 'Enter the exact organization ID verified by this session and a key name. Use 1–64 ASCII letters, digits, spaces, dots, underscores or hyphens, starting with a letter or digit. This creates one organization Admin Key, stored encrypted.',
  confirm: 'Confirm organization Admin Key creation', abort: 'Cancel creation', review: 'Review organization and name',
  mismatch: 'The organization ID must exactly match the verified organization.',
  owner: 'Organization Owner access confirmed', owned: 'Admin Key recorded', formError: 'Enter the organization ID and a valid key name.',
  challenge: 'The server sign-in session encountered a website challenge. Automatic login did not complete.'
}
const statesZh: Record<PlatformStatus, string> = {
  disabled: 'Platform 连接器尚未配置', idle: '尚未登录 Platform', logging_in: '正在登录 Platform', awaiting_verification: '等待账号验证码',
  challenge_required: '需要人工验证', ready: 'Platform 已登录', creating_admin_key: '正在创建 Admin Key', completed: 'Admin Key 已创建并保存',
  failed: '任务失败', cancelled: '任务已取消', outcome_unknown: '创建结果待核对'
}
const statesEn: Record<PlatformStatus, string> = {
  disabled: 'Platform connector is not configured', idle: 'Not logged in to Platform', logging_in: 'Logging in to Platform', awaiting_verification: 'Waiting for account verification',
  challenge_required: 'Manual challenge required', ready: 'Logged in to Platform', creating_admin_key: 'Creating Admin Key', completed: 'Admin Key created and saved',
  failed: 'Task failed', cancelled: 'Task cancelled', outcome_unknown: 'Creation outcome unknown'
}
const codesZh: Record<string, string> = {
  DESK_DISPATCHING: '提交执行请求', DESK_AUTH_CHECKED: '已核验操作权限', DESK_REQUEST_SENT: '账号台已发出请求',
  DESK_REPLY_RECEIVED: '账号台已收到回复', DESK_WAIT_TIMEOUT: '账号台等待回复超时，录入资料仍已保存。', DESK_RESPONSE_UNAVAILABLE: '账号台未取得有效回复',
  LOGIN_FAILED: '平台登录失败。', OWNER_REQUIRED: '当前组织需要 Owner 权限。', IDENTITY_MISMATCH: '平台身份与当前账号资料未匹配。',
  LAYOUT_CHANGED: '平台页面已变化，执行器需要更新。', WORKER_UNAVAILABLE: '账号台未收到执行器的有效结果；具体原因未记录。', DISABLED: 'Platform 连接器尚未配置。'
}
const codesEn: Record<string, string> = {
  DESK_DISPATCHING: 'Submitting request', DESK_AUTH_CHECKED: 'Operation permission checked', DESK_REQUEST_SENT: 'Account Desk sent the request',
  DESK_REPLY_RECEIVED: 'Account Desk received a reply', DESK_WAIT_TIMEOUT: 'Account Desk timed out waiting for a reply. Your intake record is still saved.', DESK_RESPONSE_UNAVAILABLE: 'No valid reply available to Account Desk',
  LOGIN_FAILED: 'Platform login failed.', OWNER_REQUIRED: 'Organization Owner access is required.', IDENTITY_MISMATCH: 'Platform identity does not match this account record.',
  LAYOUT_CHANGED: 'The platform page changed; the worker needs an update.', WORKER_UNAVAILABLE: 'Account Desk received no valid worker result. The specific reason was not recorded.', DISABLED: 'Platform connector is not configured.'
}
export const platformLabels = { zh, en }
export const platformStateLabels = { zh: statesZh, en: statesEn }
export const platformMessageLabels = { zh: codesZh, en: codesEn }
