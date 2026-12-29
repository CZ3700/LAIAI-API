# Chat y respuestas

Consulta `GET /v1/models` y selecciona un modelo de chat disponible. Los ejemplos usan `gpt-4o`. Sustitúyelo por el identificador elegido y guarda tu clave en la variable de entorno `API_KEY`.

### 1. Chat Completions

`POST /v1/chat/completions`

| Parámetro | Tipo | Uso |
| :--- | :--- | :--- |
| `model` | `string` | Identificador del modelo. Obligatorio. |
| `messages` | `array` | Historial de mensajes en orden cronológico. Obligatorio. |
| `stream` | `boolean` | Usa `true` para recibir eventos SSE. Por defecto, `false`. |
| `temperature` | `number` | Temperatura de muestreo entre 0 y 2. Un valor mayor aumenta la aleatoriedad. |
| `max_tokens` | `integer` | Máximo de tokens que puede generar el modelo. |
| `tools` | `array` | Herramientas que puede invocar el modelo. |

```bash
curl "{{baseUrl}}/v1/chat/completions" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-4o",
    "messages": [
      {"role": "user", "content": "Explica en una frase qué es una API."}
    ],
    "stream": false
  }'
```

### 2. Responses API

Si el cliente ya usa el formato Responses, envía `input` a `POST /v1/responses`. Se siguen aplicando las cuotas, la facturación y el registro de uso.

```json
{
  "model": "gpt-4o",
  "input": [
    {"role": "user", "content": "Hola"}
  ],
  "stream": false
}
```
