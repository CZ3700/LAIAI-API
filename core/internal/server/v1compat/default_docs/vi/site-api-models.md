# API Truy vấn Danh sách Mô hình

Truy vấn danh sách các mô hình đang hoạt động khả dụng cho API Key hiện tại (tự động lọc theo kênh khả dụng, danh sách trắng mô hình của token và quyền hiển thị cấp độ người dùng). Hỗ trợ cả **Giao thức OpenAI** và **Giao thức Google Gemini**.

### 1. Giao thức OpenAI (`GET /v1/models`)
* **Phương thức yêu cầu**: `GET {baseUrl}/v1/models` (nếu địa chỉ nhập vào đã có `/v1` ở cuối thì chỉ nối thêm `/models`, ví dụ `https://{{domain}}/v1/models`)
* **Header yêu cầu**:
```http
Authorization: Bearer <API Key>
```
* **Phân tích phản hồi**:
  Đọc mảng `data` trong JSON trả về và trích xuất trường `id` của từng mục (định dạng chuẩn OpenAI `/v1/models` `{ "data": [{ "id": "model-name" }] }`):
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

### 2. Giao thức Google Gemini (`GET /v1beta/models`)
* **Phương thức yêu cầu**: `GET {baseUrl}/v1beta/models` (nếu cuối địa chỉ đã có `/v1` hoặc `/v1beta` thì nối trực tiếp `/models`)
* **Header yêu cầu**:
```http
x-goog-api-key: <API Key>
Content-Type: application/json
```
* **Phân tích phản hồi**:
  Đọc mảng `models` trong JSON trả về, trích xuất trường `name` của từng mục và bỏ tiền tố `models/` ở đầu (định dạng gốc Google Gemini `{ "models": [{ "name": "models/gemini-..." }] }`):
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
