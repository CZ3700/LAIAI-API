# 利用可能モデル一覧 API

API キーで利用可能な有効モデル一覧を動的に取得します（有効チャネル、トークンのモデルホワイトリスト、ユーザーレベルの公開範囲で自動フィルタリングされます）。**OpenAI プロトコル**と **Google Gemini プロトコル**の両方に対応しています。

### 1. OpenAI プロトコル (`GET /v1/models`)
* **リクエスト方式**: `GET {baseUrl}/v1/models`（入力したベース URL の末尾に `/v1` が付いている場合は重複せず `/models` が結合されます。例：`https://{{domain}}/v1/models`）
* **リクエストヘッダー**:
```http
Authorization: Bearer <API Key>
```
* **レスポンス解析**:
  返却された JSON の `data` 配列を読み取り、各項目の `id` フィールドを抽出します（標準 OpenAI `/v1/models` 形式 `{ "data": [{ "id": "model-name" }] }`）：
```json
{
  "object": "list",
  "data": [
    {
      "id": "gpt-4o",
      "object": "model",
      "created": 1719441600,
      "owned_by": "OpenAI"
    }
  ]
}
```

### 2. Google Gemini プロトコル (`GET /v1beta/models`)
* **リクエスト方式**: `GET {baseUrl}/v1beta/models`（URL 末尾に `/v1` または `/v1beta` が付いている場合は直接 `/models` が結合されます）
* **リクエストヘッダー**:
```http
x-goog-api-key: <API Key>
Content-Type: application/json
```
* **レスポンス解析**:
  返却された JSON の `models` 配列を読み取り、各項目の `name` フィールドから先頭の `models/` プレフィックスを除去します（Google Gemini ネイティブ形式 `{ "models": [{ "name": "models/gemini-..." }] }`）：
```json
{
  "models": [
    {
      "name": "models/gemini-2.5-flash",
      "baseModelId": "gemini-2.5-flash",
      "displayName": "Gemini 2.5 Flash",
      "description": "",
      "supportedGenerationMethods": [
        "generateContent",
        "streamGenerateContent"
      ]
    }
  ]
}
```
