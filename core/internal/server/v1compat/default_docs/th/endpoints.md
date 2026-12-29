# รายการปลายทาง API

ต่อเส้นทางท้าย `{{baseUrl}}` และยืนยันตัวตนด้วยคีย์ API แทนที่ข้อความในวงเล็บปีกกาด้วยรหัสที่เกี่ยวข้อง

### 1. OpenAI

| API | การทำงาน | เส้นทาง | เมธอด |
| :--- | :--- | :--- | :--- |
| OpenAI | OpenAI Chat Completions | `/v1/chat/completions` | `POST` |
| OpenAI | OpenAI Responses | `/v1/responses` | `POST` |
| OpenAI | เวกเตอร์ข้อความ | `/v1/embeddings` | `POST` |
| OpenAI | สร้างภาพจากข้อความ | `/v1/images/generations` | `POST` |
| OpenAI | แก้ไขภาพ | `/v1/images/edits` | `POST` |
| OpenAI | ส่งงานสร้างวิดีโอ | `/v1/video/generations` | `POST` |
| OpenAI | ตรวจสอบสถานะงานวิดีโอ | `/v1/video/generations/{task_id}` | `GET` |
| OpenAI | ยกเลิกงานวิดีโอ | `/v1/video/generations/{task_id}` | `DELETE` |
| OpenAI | แปลงข้อความเป็นเสียงพูด (TTS) | `/v1/audio/speech` | `POST` |
| OpenAI | ถอดเสียงเป็นข้อความ (`multipart/form-data`, `file` + `model`) | `/v1/audio/transcriptions` | `POST` |
| OpenAI | แปลเสียงเป็นภาษาอังกฤษ (`multipart/form-data`, `file` + `model`) | `/v1/audio/translations` | `POST` |
| LAIAI | ยอดคงเหลือของคีย์ | `/v1/balance` | `GET` |
| LAIAI | ยอดคงเหลือรวมของบัญชี | `/v1/user/balance` | `GET` |
| LAIAI | โมเดลที่ใช้ได้ | `/v1/models` | `GET` |

### 2. Volcengine

| API | การทำงาน | เส้นทาง | เมธอด |
| :--- | :--- | :--- | :--- |
| Volcengine Ark | แชทที่เข้ากันได้กับ OpenAI | `/api/v3/chat/completions` | `POST` |
| Volcengine Ark | Responses | `/api/v3/responses` | `POST` |
| Volcengine Ark | เวกเตอร์หลายรูปแบบ | `/api/v3/embeddings/multimodal` | `POST` |
| Volcengine Ark | สร้างภาพ | `/api/v3/images/generations` | `POST` |
| Volcengine Ark | ส่งงานสร้างวิดีโอ | `/api/v3/contents/generations/tasks` | `POST` |
| Volcengine Ark | ตรวจสอบงานวิดีโอ | `/api/v3/contents/generations/tasks/{task_id}` | `GET` |
| Volcengine Ark | ยกเลิกงานวิดีโอ | `/api/v3/contents/generations/tasks/{task_id}` | `DELETE` |
| Volcengine Ark | สังเคราะห์เสียงพูด (SSE) | `/api/v3/tts/unidirectional/sse` | `POST` |
| Volcengine Ark | สังเคราะห์เสียงพูดแบบข้อมูลไบนารีเป็นส่วน | `/api/v3/tts/unidirectional` | `POST` |
| Volcengine MediaKit | ปรับปรุงวิดีโอ (Standard/Pro) | `/api/v1/tools/enhance-video` | `POST` |
| Volcengine MediaKit | ปรับปรุงวิดีโอ (Lite) | `/api/v1/tools/enhance-video-fast` | `POST` |
| Volcengine MediaKit | ปรับปรุงวิดีโอด้วย AI เชิงสร้างสรรค์ | `/api/v1/tools/enhance-video-generative` | `POST` |
| Volcengine MediaKit | ลบคำบรรยาย | `/api/v1/tools/erase-video-subtitle` | `POST` |
| Volcengine MediaKit | ตรวจสอบงานสื่อ | `/api/v1/tasks/{task_id}` | `GET` |

### 3. ผู้ให้บริการอื่น

| API | การทำงาน | เส้นทาง | เมธอด |
| :--- | :--- | :--- | :--- |
| Alibaba Bailian | สร้างวิดีโอด้วย Wan | `/api/v1/services/aigc/video-generation/video-synthesis` | `POST` |
| Alibaba Bailian | สร้างภาพด้วย Wan | `/api/v1/services/aigc/multimodal-generation/generation` | `POST` |
| Alibaba Bailian | ตรวจสอบงานแบบอะซิงโครนัส | `/api/v1/tasks/{task_id}` | `GET` |
| Alibaba Bailian | เวกเตอร์ข้อความ | `/compatible-mode/v1/embeddings` | `POST` |
| Alibaba Bailian | จัดอันดับเอกสารใหม่ | `/compatible-api/v1/reranks` | `POST` |
| Alibaba Bailian | จัดอันดับเอกสารใหม่ (API ดั้งเดิม) | `/api/v1/services/rerank/text-rerank/text-rerank` | `POST` |
| Kling AI | สร้างวิดีโอจากข้อความ | `/text-to-video/{model_id}` | `POST` |
| Kling AI | สร้างวิดีโอจากภาพ | `/image-to-video/{model_id}` | `POST` |
| Kling AI | Omni Video | `/omni-video/{model_id}` | `POST` |
| Kling AI | ตรวจสอบสถานะงาน | `/tasks` | `GET` |
| Google | สร้างเนื้อหาด้วย Gemini | `/v1/models/{model}:generateContent` | `POST` |
| Google | สร้างเนื้อหาแบบสตรีมด้วย Gemini | `/v1/models/{model}:streamGenerateContent` | `POST` |
| Google | สร้างเนื้อหาด้วย Gemini (v1beta) | `/v1beta/models/{model}:generateContent` | `POST` |
| Google | สร้างเนื้อหาแบบสตรีมด้วย Gemini (v1beta) | `/v1beta/models/{model}:streamGenerateContent` | `POST` |
| Google | Gemini Interactions | `/v1/interactions` | `POST` |
| Google | Gemini Interactions (v1beta) | `/v1beta/interactions` | `POST` |
| Anthropic | ข้อความ Claude | `/v1/messages` | `POST` |
| MiniMax | ข้อความที่เข้ากันได้กับ Anthropic | `/anthropic/v1/messages` | `POST` |
