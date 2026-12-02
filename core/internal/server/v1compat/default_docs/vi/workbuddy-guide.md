# Hướng dẫn tích hợp WorkBuddy

Tài liệu này hướng dẫn chi tiết cách kết nối laiai với ứng dụng AI **WorkBuddy**, cấu hình kênh mô hình tùy chỉnh tương thích OpenAI và thiết lập các tính năng nâng cao.

---

## 1. Chuẩn bị trước khi cấu hình

Trước khi thiết lập trên WorkBuddy, vui lòng đăng nhập vào bảng điều khiển laiai để lấy thông tin:

1. **API Base URL**: Hiển thị ở đầu trang **Quản lý Token** (ví dụ: `https://api.yourdomain.com`).
2. **API Key**: Nhấp vào **Tạo mã thông báo API** trong trang **Quản lý Token**, sao chép khóa bắt đầu bằng `sk-`.
3. **Tên mô hình (Model ID)**: Tìm mô hình mong muốn trong **Thị trường mô hình** và sao chép ID đầy đủ (ví dụ: `doubao-seed-2-1-lite-260915`).

---

## 2. Các bước tích hợp

### Bước 1: Mở cài đặt và vào mục Mô hình

1. Mở WorkBuddy, chọn **Mô hình** trong menu chức năng bên trái.
2. Tại khu vực **Mô hình tùy chỉnh** bên phải, nhấp vào nút **Thêm mô hình** ở góc trên bên phải.

![Mở cài đặt mô hình](/assets/docs/workbuddy/image1.png)

> [!NOTE]
> Cấu hình mô hình sẽ tự động được lưu vào tệp cục bộ:  
> `%USERPROFILE%\.workbuddy\models.json`

---

### Bước 2: Chọn nhà cung cấp là "Tùy chỉnh"

1. Trong hộp thoại **Thêm mô hình**, nhấp vào danh sách nhà cung cấp.
2. Cuộn xuống mục **Khác** và chọn **Tùy chỉnh**.

![Chọn nhà cung cấp tùy chỉnh](/assets/docs/workbuddy/image2.png)

---

### Bước 3: Cấu hình địa chỉ API, khóa và thông số mô hình

![Cấu hình tham số](/assets/docs/workbuddy/image3.png)

1. **Địa chỉ giao diện**: Nhập URL endpoint trò chuyện hoàn chỉnh:
   ```text
   https://<domain_cua_ban>/v1/chat/completions
   ```
   > [!IMPORTANT]
   > Phải thêm đường dẫn `/v1/chat/completions` vào sau Base URL.

2. **API Key**: Dán khóa `sk-` đã sao chép từ Quản lý Token.
3. **Kiểm tra kết nối**: Nhấp vào **Kiểm tra kết nối** và đợi thông báo màu xanh **Kết nối thành công**.
4. **Tên mô hình**: Dán ID mô hình từ thị trường mô hình (ví dụ: `doubao-seed-2-1-lite-260915`).
5. **Cấu hình nâng cao**: Chọn các tính năng phù hợp như Gọi công cụ (Tool calling), Đầu vào hình ảnh (Vision), Chế độ suy nghĩ (Thinking mode).
6. Nhấp **Lưu** ở góc dưới bên phải.

---

### Bước 4: Chọn mô hình trong khung trò chuyện và bắt đầu sử dụng

1. Quay lại giao diện trò chuyện WorkBuddy.
2. Chọn mô hình vừa thêm ở menu thả xuống góc dưới bên phải ô nhập liệu.
3. Gửi tin nhắn và bắt đầu tương tác.

![Chọn mô hình trong trò chuyện](/assets/docs/workbuddy/image4.png)
