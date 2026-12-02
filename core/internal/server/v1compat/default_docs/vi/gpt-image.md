# Tạo ảnh GPT

Các ví dụ gọi API trong hướng dẫn này tuân theo **quy chuẩn chính thức của OpenAI Images**. Điểm cuối và các tham số **tương thích hoàn toàn 100%** với thông số kỹ thuật của OpenAI. Bạn có thể sử dụng trực tiếp các SDK chính thức của OpenAI (chẳng hạn như thư viện `openai` cho Python / Node.js) hoặc các tham số tiêu chuẩn mà không cần thay đổi logic nghiệp vụ, đồng thời có thể tận dụng các tiện ích mở rộng như truyền trực tiếp URL ảnh trên web mà không cần tải tệp về máy cục bộ.

Tài liệu chính thức: [API Tạo hình ảnh (Generate)](https://developers.openai.com/api/reference/resources/images/methods/generate?site_locale=en), [API Chỉnh sửa hình ảnh (Edit)](https://developers.openai.com/api/reference/resources/images/methods/edit?site_locale=en).

---

## 1. Điểm cuối cơ bản (Endpoint)

* **Tạo hình ảnh (Generations)**: `POST https://{{domain}}/v1/images/generations`
* **Chỉnh sửa & Hoàn thiện (Edits)**: `POST https://{{domain}}/v1/images/edits`
* **Xác thực**: `Authorization: Bearer sk-your_token`
* **Định dạng yêu cầu**: `application/json` (khuyến nghị, hỗ trợ truyền trực tiếp URL ảnh) hoặc `multipart/form-data` (tải tệp nhị phân chính thức)

---

## 2. Mô hình khuyến nghị (Models)

| Mã mô hình | Đặc điểm & Thế mạnh | Tình huống sử dụng khuyến nghị |
| :--- | :--- | :--- |
| `gpt-image-2.5-flare` | **Mô hình chủ lực (Khuyến nghị)**. Tốc độ nhanh nhất, chi phí tối ưu, chi tiết sắc nét và khả năng hiểu prompt vượt trội | Lựa chọn mặc định cho môi trường sản xuất, tạo ảnh tần suất cao, ứng dụng tương tác thời gian thực |
| `gpt-image-2.5-sunburst` | **Mô hình đỉnh cao độ chính xác**. Năng lực tính toán cực lớn, chi tiết bề mặt và khả năng tái hiện bố cục phức tạp đạt đỉnh cao | Thiết kế thị giác thương mại, in áp phích cỡ lớn, đồ họa CGI chuyên nghiệp |
| `gpt-image-2` | Mô hình nền tảng thế hệ trước với độ tương thích ổn định | Duy trì tương thích với hệ thống cũ và quy trình làm việc trước đây |

---

## 3. Bảng tra cứu độ phân giải tiêu chuẩn (Size & Aspect Ratio)

Hỗ trợ tỷ lệ chuẩn chính thức và kích thước tùy chỉnh. Bạn có thể sử dụng trực tiếp các thông số dưới đây (không cần tính toán thủ công):

| Bố cục | Tỷ lệ | 1K Chuẩn (Mặc định) | 2K Độ nét cao | 4K Siêu nét (Chất lượng cao nhất) | Trường hợp sử dụng |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Hình vuông** | `1:1` | `1024x1024` | `2048x2048` | `2880x2880` | Ảnh đại diện, sản phẩm, hình vuông |
| **Màn rộng / Video** | `16:9` | `1280x720` | `2048x1152` | `3840x2160` | Hình nền máy tính, ảnh bìa video, slide |
| **Điện thoại / Áp phích** | `9:16` | `720x1280` | `1152x2048` | `2160x3840` | Hình nền điện thoại, video ngắn, áp phích dọc |
| **Khung ngang chuẩn** | `4:3` | `1024x768` | `2048x1536` | `3264x2448` | Màn hình máy tính bảng, màn hình tiêu chuẩn |
| **Khung dọc chuẩn** | `3:4` | `768x1024` | `1536x2048` | `2448x3264` | Trang chi tiết sản phẩm, bố cục tạp chí |
| **Nhiếp ảnh ngang** | `3:2` | `1536x1024` | `2048x1360` | `3504x2336` | Nhiếp ảnh máy ảnh DSLR, trang đôi tạp chí |
| **Nhiếp ảnh dọc** | `2:3` | `1024x1536` | `1360x2048` | `2336x3504` | Chân dung nhiếp ảnh, bìa sách |
| **Điện ảnh siêu rộng** | `21:9` | `1344x576` | `2016x864` | `3840x1648` | Màn hình siêu rộng, phong cảnh phong cách điện ảnh |
| **Tự thích ứng** | `auto` | Mô hình tự động suy luận kích thước phù hợp nhất dựa trên prompt | - | Sáng tạo tự do tổng quát |

> [!TIP]
> **Quy tắc kích thước tùy chỉnh**: Hỗ trợ truyền chuỗi `RỘNGxDÀI` bất kỳ (ví dụ `1536x864`), tuân thủ:
> 1. **Bội số của 16**: Cả chiều rộng và chiều cao phải chia hết cho 16;
> 2. **Giới hạn tỷ lệ**: Tỷ lệ khung hình phải nằm trong khoảng `1:3` đến `3:1` (`0.33 <= W/H <= 3.0`);
> 3. **Tổng số pixel**: Tổng pixel phải trong khoảng `[655,360, 8,294,400]` (chiều tối đa ≤ `3840`).

---

## 4. Bảng thông số yêu cầu cốt lõi

| Tên tham số | Kiểu | Bắt buộc | Mặc định | Mô tả chi tiết & Gợi ý giá trị |
| :--- | :--- | :--- | :--- | :--- |
| `model` | `string` | **Có** | - | Tên mô hình. Khuyến nghị: `gpt-image-2.5-flare`, `gpt-image-2.5-sunburst` (bản cũ: `gpt-image-2`) |
| `prompt` | `string` | **Có** | - | Mô tả hình ảnh, phong cách nghệ thuật, ánh sáng, bố cục (tối đa khoảng 32,000 ký tự) |
| `size` | `string` | Không | `auto` | Độ phân giải đầu ra. Truyền theo bảng chuẩn phía trên (như `1024x1024`, `3840x2160`) hoặc kích thước tùy chỉnh |
| `quality` | `string` | Không | `auto` | **Mức chất lượng**:<br>• `auto`: Tự động thích ứng thông minh (mặc định);<br>• `low`: Nhẹ và nhanh, thích hợp tạo phác thảo ý tưởng;<br>• `medium`: Cân bằng cho tương tác hàng ngày;<br>• `high`: Khuyến nghị cho môi trường thực tế, chi tiết tự nhiên;<br>• `xhigh` / `max`: **Độc quyền cho GPT-Image-2.5**, độ chân thực và chi tiết siêu vi mô tối đa. |
| `background` | `string` | Không | `auto` | **Độ trong suốt của nền**:<br>• `auto`: Tự động nhận diện;<br>• `transparent`: **Tạo ảnh nền trong suốt** (không cần tách nền), **bắt buộc dùng kèm `output_format="png"` hoặc `"webp"`**;<br>• `opaque`: Bắt buộc nền đặc. |
| `output_format` | `string` | Không | `png` | **Định dạng ảnh**: `png` (không mất chi tiết/hỗ trợ trong suốt), `webp` (nén cao/hỗ trợ trong suốt), `jpeg` (nén có tổn hao/không hỗ trợ trong suốt) |
| `output_compression` | `integer` | Không | `100` | **Tỷ lệ nén**: `0` ~ `100` (chỉ áp dụng cho `webp` hoặc `jpeg`). Giá trị càng nhỏ dung lượng tệp càng nhẹ |
| `moderation` | `string` | Không | `auto` | **Chính sách kiểm duyệt**: `auto` (lọc chuẩn) hoặc `low` (nới lỏng kiểm duyệt, giảm chặn nhầm tác phẩm nghệ thuật/giải phẫu) |
| `n` | `integer` | Không | `1` | Số lượng hình ảnh tạo ra (`1` ~ `10`) |
| `response_format` | `string` | Không | `url` | **Định dạng trả về**: `url` (liên kết hình ảnh do cổng lưu trữ) hoặc `b64_json` (dữ liệu Base64). Cổng tự động chuyển đổi tương thích |
| `image` | `file / string / array` | Không | - | **Chỉ dùng cho `/v1/images/edits`**: Hình ảnh tham chiếu gốc. **Hỗ trợ ảnh đơn hoặc nhiều ảnh** (tối đa 16 ảnh):<br>• Một ảnh: Chuỗi URL ảnh đơn hoặc 1 tệp Form-Data;<br>• Nhiều ảnh: Mảng các URL ảnh `["url1", "url2"]` hoặc nhiều tham số Form-Data `-F "image=@file"`;<br>• Tính tương thích: Đồng thời chấp nhận bí danh mảng `images` hoặc `image_urls`. |
| `mask` | `file / string` | Không | - | **Chỉ dùng cho `/v1/images/edits`**: Mặt nạ chỉnh sửa. Vùng trong suốt (Alpha=0) sẽ là vùng được vẽ lại |

---

## 5. Ví dụ thực tế Tạo hình ảnh (Text-to-Image)

### A. Gọi cơ bản nhanh chóng

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "prompt": "Một phi hành gia theo phong cách tối giản đứng trên bề mặt sao Hỏa đỏ, nền dải ngân hà bao la tuyệt đẹp",
    "size": "1024x1024",
    "quality": "high",
    "n": 1
  }'
```

### B. Tạo hình nền 4K siêu nét (16:9 + Chất lượng max)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-sunburst",
    "prompt": "Thành phố cyberpunk tương lai trong đêm mưa, ánh đèn neon phản chiếu trên mặt đường ướt, chi tiết siêu sắc nét",
    "size": "3840x2160",
    "quality": "max",
    "output_format": "png",
    "n": 1
  }'
```

### C. Tạo hình nền trong suốt không cần tách nền (Transparent Background)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "prompt": "Biểu tượng thư mục bằng kính mờ 3D, thiết kế giao diện hiện đại sạch sẽ, nền trong suốt hoàn toàn, không có bóng đổ",
    "size": "1024x1024",
    "background": "transparent",
    "output_format": "png"
  }'
```

---

## 6. Chỉnh sửa hình ảnh (Image Edits)

### A. Chỉnh sửa ảnh đơn / nhiều ảnh bằng JSON (Tối đa 16 ảnh)

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "image": [
      "https://example.com/assets/character.png",
      "https://example.com/assets/cyberpunk_style.png"
    ],
    "prompt": "Giữ nguyên các đặc điểm khuôn mặt của nhân vật ở ảnh đầu tiên, hòa trộn vào phong cách cyberpunk và trang phục ở ảnh thứ hai",
    "size": "1024x1024",
    "quality": "high",
    "n": 1
  }'
```

### B. Chỉnh sửa cục bộ bằng mặt nạ (Mask Inpainting)

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "image": "https://example.com/assets/my_avatar.png",
    "mask": "https://example.com/assets/mask_face.png",
    "prompt": "Thêm một cặp kính râm phi công phản quang thời thượng vào vùng mặt được che mặt nạ",
    "size": "1024x1024",
    "quality": "high"
  }'
```

### C. Tải tệp trực tiếp bằng Form-Data chính thức

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -F "model=gpt-image-2.5-flare" \
  -F "image=@/path/to/my_avatar.png" \
  -F "mask=@/path/to/mask_face.png" \
  -F "prompt=Thêm kính râm vào vùng mặt" \
  -F "size=1024x1024" \
  -F "quality=high" \
  -F "n=1"
```

---

## 7. Ví dụ phản hồi (200 OK)

### Kết quả URL mặc định:
```json
{
  "created": 1719441600,
  "data": [
    {
      "url": "https://example.com/output/img_astronaut_gptimage25.png"
    }
  ]
}
```

### Kết quả Base64 (Khi truyền `"response_format": "b64_json"`):
```json
{
  "created": 1719441600,
  "data": [
    {
      "b64_json": "iVBORw0KGgoAAAANSUhEUgAABAAAAAQACAIAAAD..."
    }
  ]
}
```
