# 모델 목록 조회 API

현재 API 키로 사용할 수 있는 활성 모델 목록을 조회합니다(활성 채널, 토큰 모델 화이트리스트 및 사용자 등급 가시성 자동 필터링). **OpenAI 프로토콜**과 **Google Gemini 프로토콜**을 모두 지원합니다.

### 1. OpenAI 프로토콜 (`GET /v1/models`)
* **요청 방식**: `GET {baseUrl}/v1/models` (입력한 주소 끝에 이미 `/v1`이 있는 경우 중복 없이 `/models`만 연결됩니다. 예: `https://{{domain}}/v1/models`)
* **요청 헤더**:
```http
Authorization: Bearer <API Key>
```
* **응답 파싱**:
  반환된 JSON의 `data` 배열에서 각 항목의 `id` 필드를 추출합니다(표준 OpenAI `/v1/models` 형식 `{ "data": [{ "id": "model-name" }] }`):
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

### 2. Google Gemini 프로토콜 (`GET /v1beta/models`)
* **요청 방식**: `GET {baseUrl}/v1beta/models` (주소 끝에 `/v1` 또는 `/v1beta`가 이미 있는 경우 `/models`를 직접 연결합니다)
* **요청 헤더**:
```http
x-goog-api-key: <API Key>
Content-Type: application/json
```
* **응답 파싱**:
  반환된 JSON의 `models` 배열에서 각 항목의 `name` 필드를 읽고 앞부분의 `models/` 접두사를 제거합니다(Google Gemini 네이티브 형식 `{ "models": [{ "name": "models/gemini-..." }] }`):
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
