# Consultar los modelos disponibles

La lista depende de los canales activos, los modelos autorizados para la clave y el nivel de acceso de tu cuenta. Usa el identificador devuelto en el campo `model` de tus solicitudes.

### 1. OpenAI

```bash
curl "{{baseUrl}}/v1/models" \
  -H "Authorization: Bearer $API_KEY"
```

Lee el campo `id` de cada elemento de `data`. Si la URL base ya termina en `/v1`, añade solo `/models`. Volcengine Ark también admite `GET /api/v3/models`.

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

Usa `baseModelId` de cada elemento de `models` o quita el prefijo `models/` del campo `name`. También puedes usar `GET /v1/models` con el encabezado `x-goog-api-key`.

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
