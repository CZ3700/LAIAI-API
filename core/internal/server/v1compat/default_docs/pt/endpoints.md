# Lista de endpoints

Acrescente o caminho a `{{baseUrl}}` e autentique a solicitação com a chave de API. Substitua os valores entre chaves pelos identificadores correspondentes.

### 1. OpenAI

| API | Operação | Caminho | Método |
| :--- | :--- | :--- | :--- |
| OpenAI | OpenAI Chat Completions | `/v1/chat/completions` | `POST` |
| OpenAI | OpenAI Responses | `/v1/responses` | `POST` |
| OpenAI | Vetores de texto | `/v1/embeddings` | `POST` |
| OpenAI | Geração de imagens a partir de texto | `/v1/images/generations` | `POST` |
| OpenAI | Edição de imagens | `/v1/images/edits` | `POST` |
| OpenAI | Enviar tarefa de vídeo | `/v1/video/generations` | `POST` |
| OpenAI | Consultar status do vídeo | `/v1/video/generations/{task_id}` | `GET` |
| OpenAI | Cancelar tarefa de vídeo | `/v1/video/generations/{task_id}` | `DELETE` |
| OpenAI | Síntese de voz (TTS) | `/v1/audio/speech` | `POST` |
| OpenAI | Transcrição de áudio (`multipart/form-data`, `file` + `model`) | `/v1/audio/transcriptions` | `POST` |
| OpenAI | Tradução de áudio para inglês (`multipart/form-data`, `file` + `model`) | `/v1/audio/translations` | `POST` |
| LAIAI | Saldo da chave | `/v1/balance` | `GET` |
| LAIAI | Saldo total da conta | `/v1/user/balance` | `GET` |
| LAIAI | Modelos disponíveis | `/v1/models` | `GET` |

### 2. Volcengine

| API | Operação | Caminho | Método |
| :--- | :--- | :--- | :--- |
| Volcengine Ark | Chat compatível com a OpenAI | `/api/v3/chat/completions` | `POST` |
| Volcengine Ark | Responses | `/api/v3/responses` | `POST` |
| Volcengine Ark | Vetores multimodais | `/api/v3/embeddings/multimodal` | `POST` |
| Volcengine Ark | Geração de imagens | `/api/v3/images/generations` | `POST` |
| Volcengine Ark | Enviar tarefa de vídeo | `/api/v3/contents/generations/tasks` | `POST` |
| Volcengine Ark | Consultar tarefa de vídeo | `/api/v3/contents/generations/tasks/{task_id}` | `GET` |
| Volcengine Ark | Cancelar tarefa de vídeo | `/api/v3/contents/generations/tasks/{task_id}` | `DELETE` |
| Volcengine Ark | Síntese de voz (SSE) | `/api/v3/tts/unidirectional/sse` | `POST` |
| Volcengine Ark | Síntese de voz em blocos binários | `/api/v3/tts/unidirectional` | `POST` |
| Volcengine MediaKit | Melhoria de vídeo (Standard/Pro) | `/api/v1/tools/enhance-video` | `POST` |
| Volcengine MediaKit | Melhoria de vídeo (Lite) | `/api/v1/tools/enhance-video-fast` | `POST` |
| Volcengine MediaKit | Melhoria generativa de vídeo | `/api/v1/tools/enhance-video-generative` | `POST` |
| Volcengine MediaKit | Remover legendas | `/api/v1/tools/erase-video-subtitle` | `POST` |
| Volcengine MediaKit | Consultar tarefa de mídia | `/api/v1/tasks/{task_id}` | `GET` |

### 3. Outros provedores

| API | Operação | Caminho | Método |
| :--- | :--- | :--- | :--- |
| Alibaba Bailian | Gerar vídeo com Wan | `/api/v1/services/aigc/video-generation/video-synthesis` | `POST` |
| Alibaba Bailian | Gerar imagens com Wan | `/api/v1/services/aigc/multimodal-generation/generation` | `POST` |
| Alibaba Bailian | Consultar tarefa assíncrona | `/api/v1/tasks/{task_id}` | `GET` |
| Alibaba Bailian | Vetores de texto | `/compatible-mode/v1/embeddings` | `POST` |
| Alibaba Bailian | Reclassificar documentos | `/compatible-api/v1/reranks` | `POST` |
| Alibaba Bailian | Reclassificar documentos (API nativa) | `/api/v1/services/rerank/text-rerank/text-rerank` | `POST` |
| Kling AI | Texto para vídeo | `/text-to-video/{model_id}` | `POST` |
| Kling AI | Imagem para vídeo | `/image-to-video/{model_id}` | `POST` |
| Kling AI | Omni Video | `/omni-video/{model_id}` | `POST` |
| Kling AI | Consultar status da tarefa | `/tasks` | `GET` |
| Google | Gerar conteúdo com Gemini | `/v1/models/{model}:generateContent` | `POST` |
| Google | Gerar conteúdo em streaming com Gemini | `/v1/models/{model}:streamGenerateContent` | `POST` |
| Google | Gerar conteúdo com Gemini (v1beta) | `/v1beta/models/{model}:generateContent` | `POST` |
| Google | Gerar conteúdo em streaming com Gemini (v1beta) | `/v1beta/models/{model}:streamGenerateContent` | `POST` |
| Google | Gemini Interactions | `/v1/interactions` | `POST` |
| Google | Gemini Interactions (v1beta) | `/v1beta/interactions` | `POST` |
| Anthropic | Mensagens do Claude | `/v1/messages` | `POST` |
| MiniMax | Mensagens compatíveis com a Anthropic | `/anthropic/v1/messages` | `POST` |
