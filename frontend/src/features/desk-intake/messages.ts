export const exampleRecords = [
  'demo.one@example.invalid---DemoPass1---DemoFactor1',
  'demo.two@example.invalid----DemoPass2----DemoFactor2----https://mail.example.invalid/demo',
  'demo.three@example.invalid---DemoPass3---DemoFactor3---Demo team'
].join('\n')

export const intakeMessages = {
  zh: {
    remove: '删除', confirmDelete: '确认删除录入资料', deleteScope: '仅删除账号台的私有录入资料。平台账号与已授权账号保持原样。',
    deleteInUse: '该资料正被任务使用。请在任务结束后再删除。', deleteError: '删除结果未确认。请关闭窗口并刷新列表核对。',
    title: '批量录入', records: '账号资料', paste: '账号资料', file: '从文本文件载入', back: '返回首页',
    format: '每行一条：账号、密码、二次验证资料，第四列可填 HTTPS 收件地址或公开备注。用 --- 或 ---- 分隔，最多 100 条。',
    rules: '字段含分隔符时如何填写？', quoting: '用双引号包住整个字段；字段内的双引号写作两个双引号。',
    buffered: '资料已载入，待预览。', preview: '预览资料', confirm: '确认录入', discard: '取消', close: '关闭',
    account: '账号', password: '密码', factor: '二次验证资料', mailbox: '收件地址', note: '公开备注',
    filled: '已填写', created: '录入时间', review: '核对本批公开资料', saveHint: '确认仅保存资料；官方授权需另行发起。',
    empty: '暂无录入资料。', loadError: '读取资料失败。', failed: '录入失败。请重新载入资料再试。',
    blocked: '管理员验证未通过，资料已清除。', invalid: '资料格式有误，或超出批次限制。', line: '行号：',
    reload: '重新读取资料', prev: '上一页资料', next: '下一页资料', auth: '前往官方授权', busy: '处理中…',
    inserted: '已录入', skipped: '已跳过', loading: '读取资料中…', action: '操作'
  },
  en: {
    remove: 'Delete', confirmDelete: 'Confirm deletion of intake record', deleteScope: 'Only the private intake record will be deleted. Platform and authorized accounts are unchanged.',
    deleteInUse: 'An active task is using this record. Wait for the task to finish before deleting it.', deleteError: 'Deletion could not be confirmed. Close this dialog and refresh the list to check.',
    title: 'Batch intake', records: 'Account records', paste: 'Account records', file: 'Load from text file', back: 'Back to account desk',
    format: 'One record per line: account, password, second factor, then an optional HTTPS mailbox URL or public note. Separate fields with --- or ----. Up to 100 records.',
    rules: 'Fields containing separators', quoting: 'Wrap the entire field in double quotes; write two double quotes for a literal quote inside it.',
    buffered: 'Records loaded for preview.', preview: 'Preview records', confirm: 'Confirm intake', discard: 'Cancel', close: 'Close',
    account: 'Account', password: 'Password', factor: 'Second factor', mailbox: 'Mailbox', note: 'Public note',
    filled: 'Filled in', created: 'Added', review: 'Review public details', saveHint: 'Confirmation saves records only. Official authorization is a separate action.',
    empty: 'No account records yet.', loadError: 'Account records could not be loaded.', failed: 'Intake failed. Load the records again to retry.',
    blocked: 'Administrator verification failed. Input cleared.', invalid: 'Invalid format or batch limit exceeded.', line: 'Line: ',
    reload: 'Reload records', prev: 'Previous records page', next: 'Next records page', auth: 'Open official authorization', busy: 'Working…',
    inserted: 'Inserted', skipped: 'Skipped', loading: 'Loading records…', action: 'Action'
  }
} as const

export type IntakeMessage = keyof typeof intakeMessages.en
