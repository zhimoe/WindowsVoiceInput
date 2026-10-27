# VoiceInput for Windows

Windows 托盘语音输入工具。按住 `Ctrl+Alt+Space` 后连接实验室 WebSocket ASR，实时发送 PCM、显示中间识别结果；松开后等待最终结果，并把文字输入到录音开始时所在的编辑器、IDE、浏览器表单或其他已聚焦输入控件。

交付文件统一使用 `VoiceInput` 名称：

- Windows AMD64 构建：`dist\VoiceInput.exe`

## 使用

1. 运行 `VoiceInput.exe`。程序不显示控制台，首次运行会创建并打开 `%APPDATA%\VoiceInput\config.json`。

2. 填写实验室分配的 `api_key`，也可以把它放在 `asr_api_url` 的 `apikey` 查询参数中。
3. 保存配置并重新运行，托盘区会出现 VoiceInput 图标。
4. 在输入框中按住 `Ctrl+Alt+Space`。听到提示音后说话，底部胶囊会显示实时结果；松开快捷键后等待 `TranscribeCompleted`，最终文字会自动进入原输入框。

托盘菜单提供：

- 启动/关闭语音输入：只注册或释放快捷键，不退出程序；关闭时也会取消正在进行的录音或请求。
- 识别语言：English、简体中文、繁体中文、日语、韩语；默认简体中文，选择会写回配置。
- LLM 校正：启用/停用，以及打开配置。
- 识别剪贴板图片：读取最近一次截图或复制的图片，调用视觉模型识别文字；结果会覆盖剪贴板中的图片并写入日志，之后可手动粘贴到需要的位置。
- 打开配置。
- 退出。

程序首次正常运行时会写入当前用户的启动项，之后默认随 Windows 登录启动。只允许一个实例运行。

## 配置

```json
{
  "asr_api_url": "ws://asr-online-gch.paasuat.cmbchina.cn/v1/asr/ws",
  "api_key": "sk-...",
  "language": "zh-CN",
  "request_timeout_seconds": 90,
  "max_recording_seconds": 120,
  "llm_enabled": false,
  "llm_api_url": "https://api.openai.com/v1/chat/completions",
  "llm_api_key": "sk-...",
  "llm_model": "gpt-4.1-mini",
  "ocr_api_url": "https://api.openai.com/v1/chat/completions",
  "ocr_api_key": "sk-...",
  "ocr_model": "gpt-4.1-mini",
  "ocr_prompt": "识别图片中的所有可见文字，保持原始语言、阅读顺序、段落和换行；表格尽量使用 Markdown 表格表示。只返回识别结果，不要解释，不要添加图片中不存在的内容。"
}
```

每次录音建立一个 WebSocket 会话：

1. 发送带唯一 `reqId` 和 `filename` 的 `Start` JSON，使用 `convert=false`。
2. Windows `waveIn` 每 100ms 产生一个 3200 字节的二进制包，格式固定为 PCM 16-bit、16000 Hz、单声道，发送速率约 32000 字节/秒。
3. `ResultUpdated` 和 `EndOfSentence` 会立即更新悬浮胶囊；句末结果按 `sentence_index` 累积。
4. 松开快捷键后先排空已采集音频，再发送 `{"action":"Stop"}`；收到 `TranscribeCompleted` 后才关闭连接并输入最终文字。

若异常断开前已经收到句末或中间结果，会保留最后可用文字；`TaskFailed` 会在日志中包含状态码和 `task_id`。

LLM 校正使用 OpenAI 兼容的 Chat Completions 接口。提示词只允许修复明确的语音识别错误（如“配森→Python”“杰森→JSON”），不润色、不改写、不删减；校正请求失败时自动使用原始转写。`llm_api_key` 可以完全留空以适配免鉴权内网服务。

剪贴板 OCR 使用完全独立的 `ocr_api_url`、`ocr_api_key`、`ocr_model` 和 `ocr_prompt`，并且不受 `llm_enabled` 开关影响。右键单击托盘图标并选择“识别剪贴板图片”即可执行；支持剪贴板中的 PNG、24 位 DIB 和 32 位 DIB 截图。识别成功后，文字会替换剪贴板中的原图片并记录到 `VoiceInput.log`，程序不会自动输入文字，可在需要的位置手动粘贴。请求使用 OpenAI 兼容的 Chat Completions 格式，以 `data:image/png;base64,...` 形式发送图片，并设置 `stream: false`；`ocr_api_url` 应填写完整的接口地址（例如以 `/v1/chat/completions` 结尾），所选 OCR 模型必须支持图像输入。

配置也支持环境变量覆盖：

- `VOICE_INPUT_ASR_API_URL`
- `VOICE_INPUT_API_KEY`
- `VOICE_INPUT_LANGUAGE`

当前实验室协议没有语言参数，因此托盘语言选择仍会保存偏好，但不会写入 `Start` 请求；服务端是否支持多语言由 ASR 模型配置决定。

程序文件和日志位于 EXE 所在目录，配置文件使用 Windows 的用户配置目录：

```text
VoiceInput.exe
VoiceInput.log
%APPDATA%\VoiceInput\config.json
```

`VoiceInput.log` 会记录启动、快捷键、ASR、录音、LLM 校正、OCR 和文字注入中的必要状态及错误；为便于排查图片识别结果，OCR 识别正文也会写入日志。日志不会记录 API Key、图片或音频。剪贴板图片只在内存中读取和编码，不生成临时图片文件；音频也只在内存中的循环缓冲区流转。由于日志需要写入 EXE 所在目录，请勿将程序放在当前用户无写权限的目录。

## 构建

要求 Go 1.27 或更高版本：

```powershell
cd windows
.\build.ps1
```

构建固定使用 `GOOS=windows`、`GOARCH=amd64` 和 `CGO_ENABLED=0`，不再生成 ARM 版本。`-H=windowsgui` 确保产物 `dist\VoiceInput.exe` 不会打开控制台窗口。录音使用 Windows 自带 API，无需 ffmpeg 或额外 DLL；WebSocket 客户端依赖 `github.com/coder/websocket`。

依赖已经提交到 `windows\vendor`，`build.ps1` 会显式使用 `-mod=vendor`。将整个 `windows` 目录复制到没有外网的 Windows 机器后，只要安装了 Go 1.27 或更高版本即可离线测试和构建，无需执行 `go mod download`。

## 注意事项

- 麦克风权限：在“设置 → 隐私和安全性 → 麦克风”中允许桌面应用使用麦克风。
- 权限隔离：普通权限程序不能向管理员权限窗口注入输入；两者需使用相同权限级别。
- 快捷键冲突：如果其他程序已注册 `Ctrl+Alt+Space`，托盘仍会运行，可在释放冲突后点击“启动语音输入”重试。
- 当前测试构建未做代码签名，Windows 可能显示未知发布者提示。
