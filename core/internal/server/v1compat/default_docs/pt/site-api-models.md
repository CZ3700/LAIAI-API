# Consultar os modelos disponíveis

A lista depende dos canais ativos, dos modelos autorizados para a chave e do nível de acesso da sua conta. Use o identificador retornado no campo `model` das solicitações.

### 1. OpenAI

```bash
curl "{{baseUrl}}/v1/models" \
  -H "Authorization: Bearer $API_KEY"
```

Leia o campo `id` de cada item de `data`. Se a URL base já terminar em `/v1`, acrescente apenas `/models`. O Volcengine Ark também aceita `GET /api/v3/models`.

```json
{
  "object": "list",
  "data": [
    {"id": "gpt-4o", "object": "model", "owned_by": "OpenAI"},
    {"id": "gemini-2.5-flash", "object": "model", "owned_by": "Google"}
  ]
}
```

### 2. Google Gemini

```bash
curl "{{baseUrl}}/v1beta/models" \
  -H "x-goog-api-key: $API_KEY" \
  -H "Content-Type: application/json"
```

Use o campo `baseModelId` de cada item de `models` ou remova o prefixo `models/` do campo `name`. Você também pode usar `GET /v1/models` com o cabeçalho `x-goog-api-key`.

```json
{
  "models": [
    {
      "name": "models/gemini-2.5-flash",
      "baseModelId": "gemini-2.5-flash",
      "displayName": "Gemini 2.5 Flash",
      "supportedGenerationMethods": ["generateContent", "streamGenerateContent"]
    }
  ]
}
```
