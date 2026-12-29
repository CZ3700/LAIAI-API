# Chat e respostas

Consulte `GET /v1/models` e escolha um modelo de chat disponível. Os exemplos usam `gpt-4o`. Substitua-o pelo identificador escolhido e salve a chave na variável de ambiente `API_KEY`.

### 1. Chat Completions

`POST /v1/chat/completions`

| Parâmetro | Tipo | Uso |
| :--- | :--- | :--- |
| `model` | `string` | Identificador do modelo. Obrigatório. |
| `messages` | `array` | Histórico de mensagens em ordem cronológica. Obrigatório. |
| `stream` | `boolean` | Use `true` para receber eventos SSE. O padrão é `false`. |
| `temperature` | `number` | Temperatura de amostragem de 0 a 2. Valores maiores aumentam a aleatoriedade. |
| `max_tokens` | `integer` | Limite de tokens que o modelo pode gerar. |
| `tools` | `array` | Ferramentas que o modelo pode chamar. |

```bash
curl "{{baseUrl}}/v1/chat/completions" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-4o",
    "messages": [
      {"role": "user", "content": "Explique em uma frase o que é uma API."}
    ],
    "stream": false
  }'
```

### 2. Responses API

Se o cliente já usa o formato Responses, envie `input` para `POST /v1/responses`. As cotas, a cobrança e o registro de uso continuam valendo.

```json
{
  "model": "gpt-4o",
  "input": [
    {"role": "user", "content": "Olá"}
  ],
  "stream": false
}
```
