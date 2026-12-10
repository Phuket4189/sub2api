const en = {
  automatic: 'Receive callback locally', manual: 'Paste callback manually', download: 'Download session receiver', connect: 'Connect receiver',
  steps: 'Download and inspect the Python 3.8+ script. On this computer, run the command below from the download folder. Port 1455 must be free on both IPv4 and IPv6 loopback.',
  next: 'After the terminal says Ready, connect the receiver. Keep both windows open and sign in yourself on auth.openai.com. Your approval saves this account to the desk only.',
  connecting: 'Connecting to localhost…', ready: 'Receiver connected. Open OpenAI to sign in and approve this account.',
  connection: 'Receiver connection failed or closed. Check the terminal and popup settings, reconnect, or use manual completion.',
  expired: 'This session expired. Start a new authorization.', denied: 'Authorization was declined. Start again to retry.',
  localStop: 'To cancel or paste manually, stop the receiver with Ctrl+C first. It otherwise exits after the first matching callback or when this session expires.'
}
const zh: typeof en = {
  automatic: '本机自动接收回调', manual: '手动粘贴回调', download: '下载本次会话接收器', connect: '连接接收器',
  steps: '下载并检查 Python 3.8+ 脚本，在此电脑的下载目录运行以下命令。本机 IPv4 和 IPv6 的 1455 端口均需空闲。',
  next: '终端显示 Ready 后连接接收器。保留两个窗口，亲自在 auth.openai.com 登录并确认同意。完成后仅保存到账号台。',
  connecting: '正在连接本机接收器…', ready: '接收器已连接。打开 OpenAI 授权页，登录并同意本次授权。',
  connection: '本机接收器未连接或窗口已关闭。可检查终端及弹窗设置后重连，或手动粘贴回调。',
  expired: '本次授权已过期，请重新获取链接。', denied: '本次授权已取消，可重新发起。',
  localStop: '取消或改用手动回填前，请先在终端按 Ctrl+C 停止接收器。收到首个有效回调或会话到期后，接收器自动退出。'
}
export const consentLabels = { en, zh }
