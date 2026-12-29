# Lista de endpoints

Añade la ruta a `{{baseUrl}}` y autentica la solicitud con tu clave de API. Sustituye los valores entre llaves por los identificadores correspondientes.

### 1. OpenAI

| API | Operación | Ruta | Método |
| :--- | :--- | :--- | :--- |
| OpenAI | OpenAI Chat Completions | `/v1/chat/completions` | `POST` |
| OpenAI | OpenAI Responses | `/v1/responses` | `POST` |
| OpenAI | Vectores de texto | `/v1/embeddings` | `POST` |
| OpenAI | Generación de imágenes a partir de texto | `/v1/images/generations` | `POST` |
| OpenAI | Edición de imágenes | `/v1/images/edits` | `POST` |
| OpenAI | Enviar tarea de vídeo | `/v1/video/generations` | `POST` |
| OpenAI | Consultar estado de vídeo | `/v1/video/generations/{task_id}` | `GET` |
| OpenAI | Cancelar tarea de vídeo | `/v1/video/generations/{task_id}` | `DELETE` |
| OpenAI | Síntesis de voz (TTS) | `/v1/audio/speech` | `POST` |
| OpenAI | Transcripción de audio (`multipart/form-data`, `file` + `model`) | `/v1/audio/transcriptions` | `POST` |
| OpenAI | Traducción de audio al inglés (`multipart/form-data`, `file` + `model`) | `/v1/audio/translations` | `POST` |
| LAIAI | Saldo de la clave | `/v1/balance` | `GET` |
| LAIAI | Saldo total de la cuenta | `/v1/user/balance` | `GET` |
| LAIAI | Modelos disponibles | `/v1/models` | `GET` |

### 2. Volcengine

| API | Operación | Ruta | Método |
| :--- | :--- | :--- | :--- |
| Volcengine Ark | Chat compatible con OpenAI | `/api/v3/chat/completions` | `POST` |
| Volcengine Ark | Responses | `/api/v3/responses` | `POST` |
| Volcengine Ark | Vectores multimodales | `/api/v3/embeddings/multimodal` | `POST` |
| Volcengine Ark | Generación de imágenes | `/api/v3/images/generations` | `POST` |
| Volcengine Ark | Enviar tarea de vídeo | `/api/v3/contents/generations/tasks` | `POST` |
| Volcengine Ark | Consultar tarea de vídeo | `/api/v3/contents/generations/tasks/{task_id}` | `GET` |
| Volcengine Ark | Cancelar tarea de vídeo | `/api/v3/contents/generations/tasks/{task_id}` | `DELETE` |
| Volcengine Ark | Síntesis de voz (SSE) | `/api/v3/tts/unidirectional/sse` | `POST` |
| Volcengine Ark | Síntesis de voz en bloques binarios | `/api/v3/tts/unidirectional` | `POST` |
| Volcengine MediaKit | Mejora de vídeo (Standard/Pro) | `/api/v1/tools/enhance-video` | `POST` |
| Volcengine MediaKit | Mejora de vídeo (Lite) | `/api/v1/tools/enhance-video-fast` | `POST` |
| Volcengine MediaKit | Mejora generativa de vídeo | `/api/v1/tools/enhance-video-generative` | `POST` |
| Volcengine MediaKit | Eliminar subtítulos | `/api/v1/tools/erase-video-subtitle` | `POST` |
| Volcengine MediaKit | Consultar tarea multimedia | `/api/v1/tasks/{task_id}` | `GET` |

### 3. Otros proveedores

| API | Operación | Ruta | Método |
| :--- | :--- | :--- | :--- |
| Alibaba Bailian | Generar vídeo con Wan | `/api/v1/services/aigc/video-generation/video-synthesis` | `POST` |
| Alibaba Bailian | Generar imágenes con Wan | `/api/v1/services/aigc/multimodal-generation/generation` | `POST` |
| Alibaba Bailian | Consultar tarea asíncrona | `/api/v1/tasks/{task_id}` | `GET` |
| Alibaba Bailian | Vectores de texto | `/compatible-mode/v1/embeddings` | `POST` |
| Alibaba Bailian | Reordenar documentos | `/compatible-api/v1/reranks` | `POST` |
| Alibaba Bailian | Reordenar documentos (API nativa) | `/api/v1/services/rerank/text-rerank/text-rerank` | `POST` |
| Kling AI | Texto a vídeo | `/text-to-video/{model_id}` | `POST` |
| Kling AI | Imagen a vídeo | `/image-to-video/{model_id}` | `POST` |
| Kling AI | Omni Video | `/omni-video/{model_id}` | `POST` |
| Kling AI | Consultar estado de la tarea | `/tasks` | `GET` |
| Google | Generar contenido con Gemini | `/v1/models/{model}:generateContent` | `POST` |
| Google | Generar contenido en streaming con Gemini | `/v1/models/{model}:streamGenerateContent` | `POST` |
| Google | Generar contenido con Gemini (v1beta) | `/v1beta/models/{model}:generateContent` | `POST` |
| Google | Generar contenido en streaming con Gemini (v1beta) | `/v1beta/models/{model}:streamGenerateContent` | `POST` |
| Google | Gemini Interactions | `/v1/interactions` | `POST` |
| Google | Gemini Interactions (v1beta) | `/v1beta/interactions` | `POST` |
| Anthropic | Mensajes de Claude | `/v1/messages` | `POST` |
| MiniMax | Mensajes compatibles con Anthropic | `/anthropic/v1/messages` | `POST` |
