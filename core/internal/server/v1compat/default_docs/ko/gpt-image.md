# GPT 이미지 생성

본 가이드의 호출 예제는 **OpenAI Images 공식 규격**을 따릅니다. 엔드포인트와 매개변수는 OpenAI 공식 사양과 **100% 완전 호환**되므로, OpenAI 공식 SDK(Python / Node.js `openai` 라이브러리 등) 또는 공식 표준 매개변수를 사용하여 기존 비즈니스 로직 변경 없이 그대로 호출할 수 있습니다. 또한 웹 이미지 URL을 직접 전달하는 편리한 확장 기능도 지원합니다.

공식 레퍼런스: [이미지 생성 API (Generate)](https://developers.openai.com/api/reference/resources/images/methods/generate?site_locale=en), [이미지 편집 API (Edit)](https://developers.openai.com/api/reference/resources/images/methods/edit?site_locale=en).

---

## 1. 기본 호출 주소 (Endpoint)

* **텍스트 투 이미지 (Generations)**: `POST https://{{domain}}/v1/images/generations`
* **이미지 편집 및 인페인팅 (Edits)**: `POST https://{{domain}}/v1/images/edits`
* **인증 방식**: `Authorization: Bearer sk-your_token`
* **요청 형식**: `application/json` (권장, 이미지 웹 URL 직송 지원) 또는 `multipart/form-data` (공식 바이너리 파일 업로드)

---

## 2. 추천 모델 안내 (Models)

| 모델 ID | 특징 및 포지셔닝 | 권장 사용 시나리오 |
| :--- | :--- | :--- |
| `gpt-image-2.5-flare` | **추천 주력 모델**. 가장 빠른 생성 속도, 최적의 비용, 뛰어난 디테일 및 프롬프트 준수력 | 상용 서비스 기본 권장, 대규모 생성, 실시간 대화형 애플리케이션 |
| `gpt-image-2.5-sunburst` | **플래그십 고정밀 모델**. 최고 사양의 연산, 극상의 텍스처 및 복잡한 구도 연출 | 상업 디자인, 대형 인쇄물, 하이엔드 그래픽 아트 |
| `gpt-image-2` | 안정적인 호환성을 갖춘 이전 세대 기본 모델 | 레거시 업무 파이프라인 및 이전 시스템 호환 |

---

## 3. 권장 해상도 및 규격 (Size & Aspect Ratio)

공식 표준 비율과 사용자 지정 규격을 모두 지원합니다. 아래 표준 해상도를 그대로 지정하시면 됩니다:

| 구도 유형 | 화면 비율 | 1K 표준 (기본 권장) | 2K 고해상도 | 4K 초고화질 (최고 품질) | 주요 활용 분야 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **정사각형** | `1:1` | `1024x1024` | `2048x2048` | `2880x2880` | 프로필 사진, 상품 썸네일, 정사각 아트 |
| **와이드스크린 / 영상** | `16:9` | `1280x720` | `2048x1152` | `3840x2160` | PC 배경화면, 유튜브 썸네일, 프레젠테이션 |
| **스마트폰 세로 / 포스터**| `9:16` | `720x1280` | `1152x2048` | `2160x3840` | 모바일 배경화면, 숏폼 커버, 세로형 포스터 |
| **기존 가로 비율** | `4:3` | `1024x768` | `2048x1536` | `3264x2448` | 태블릿 뷰어, 표준 디스플레이 |
| **기존 세로 비율** | `3:4` | `768x1024` | `1536x2048` | `2448x3264` | 상세페이지, 매거진 레이아웃 |
| **DSLR 카메라 가로** | `3:2` | `1536x1024` | `2048x1360` | `3504x2336` | 전문 사진 스타일 그래픽, 화보 |
| **DSLR 카메라 세로** | `2:3` | `1024x1536` | `1360x2048` | `2336x3504` | 인물 사진, 도서 표지 |
| **시네마틱 와이드** | `21:9` | `1344x576` | `2016x864` | `3840x1648` | 울트라와이드 모니터 배경, 영화풍 파노라마 |
| **자동 판단** | `auto` | 프롬프트 의미에 맞추어 모델이 최적 규격 판단 | - | 일반적인 자유 생성 |

> [!TIP]
> **사용자 정의 해상도 규격**: 임의의 `너비x높이`(예: `1536x864`)를 직접 지정할 수 있습니다:
> 1. **16의 배수**: 너비와 높이 모두 16의 배수여야 합니다.
> 2. **비율 제한**: 가로세로 비율이 `1:3` ~ `3:1` 범위 이내여야 합니다 (`0.33 <= W/H <= 3.0`).
> 3. **총 픽셀 수**: 전체 픽셀이 `655,360` ~ `8,294,400` 사이여야 합니다 (한 변의 최대 길이 ≤ 3840). 단, `2560x1440`을 초과하는 4K 규격은 생성 시간이 다소 증가합니다.

---

## 4. 핵심 요청 매개변수 안내

| 파라미터 | 타입 | 필수 | 기본값 | 기능 설명 및 권장값 |
| :--- | :--- | :--- | :--- | :--- |
| `model` | `string` | **예** | - | 모델 명칭. 권장: `gpt-image-2.5-flare`, `gpt-image-2.5-sunburst` (구버전: `gpt-image-2`) |
| `prompt` | `string` | **예** | - | 생성할 이미지의 내용, 스타일, 조명, 구도 설명 (최대 약 32,000자 지원) |
| `size` | `string` | 아니오 | `auto` | 출력 해상도. 위 표의 규격(예: `1024x1024`, `3840x2160`) 또는 사용자 지정 규격 |
| `quality` | `string` | 아니오 | `auto` | **품질 등급**:<br>• `auto`: 자동 최적화 (기본값);<br>• `low`: 가볍고 빠른 생성 (시안 기획용);<br>• `medium`: 일상 서비스용 균형 등급;<br>• `high`: 상용 서비스 권장 품질, 풍부한 텍스처;<br>• `xhigh` / `max`: **GPT-Image-2.5 독점 최고 화질**. 미세 디테일과 광원 효과 극대화. |
| `background` | `string` | 아니오 | `auto` | **배경 투명도 제어**:<br>• `auto`: 자동 판단;<br>• `transparent`: **투명 배경 이미지 생성** (누끼 불필요), **`output_format="png"` 또는 `"webp"` 필수**;<br>• `opaque`: 불투명 배경 적용. |
| `output_format` | `string` | 아니오 | `png` | **이미지 포맷**: `png` (무손실/투명 지원), `webp` (고압축/투명 지원), `jpeg` (손실/투명 미지원) |
| `output_compression` | `integer` | 아니오 | `100` | **압축률**: `0` ~ `100` (`webp` 또는 `jpeg` 사용 시에만 유효). 수치가 낮을수록 용량 경량화 |
| `moderation` | `string` | 아니오 | `auto` | **검열 정책**: `auto` (표준 필터링) 또는 `low` (완화 필터링, 예술 및 의학 표현 오차단 감소) |
| `n` | `integer` | 아니오 | `1` | 생성할 이미지 장수 (`1` ~ `10`) |
| `response_format` | `string` | 아니오 | `url` | **응답 페이로드 형식**: `url` (게이트웨이 호스팅 링크) 또는 `b64_json` (Base64 데이터). 게이트웨이가 자동 변환 |
| `image` | `file / string / array` | 아니오 | - | **`/v1/images/edits` 전용**：참조 원본 이미지. **단일 또는 다중 이미지(최대 16장) 지원**：<br>• 단일: 단일 URL 문자열 또는 단일 Form-Data 파일；<br>• 다중: URL 배열 `["url1", "url2"]` 또는 여러 Form-Data 파라미터 `-F "image=@file"`；<br>• 호환성：`images` 또는 `image_urls` 배열 형태도 지원. |
| `mask` | `file / string` | 아니오 | - | **`/v1/images/edits` 전용**：인페인팅 마스크. 투명 영역(Alpha=0)이 재합성 영역이 됩니다 |

---

## 5. 텍스트 투 이미지 실전 예제 (Text-to-Image)

### A. 빠른 시작 기본 호출

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "prompt": "붉은 화성 지표면에 서 있는 미니멀리즘 스타일의 우주비행사, 배경에 펼쳐진 웅장한 은하수",
    "size": "1024x1024",
    "quality": "high",
    "n": 1
  }'
```

### B. 4K 초고화질 배경화면 생성 (16:9 + 최고 품질 max)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-sunburst",
    "prompt": "비 내리는 미래형 사이버펑크 도시의 밤거리, 젖은 도로에 반사되는 화려한 네온사인, 극도의 질감 표현",
    "size": "3840x2160",
    "quality": "max",
    "output_format": "png",
    "n": 1
  }'
```

### C. 누끼 불필요 투명 배경 아이콘 생성 (Transparent Background)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "prompt": "입체감 있는 반투명 유리 폴더 아이콘, 모던 UI 디자인, 그림자 없는 완전한 투명 배경",
    "size": "1024x1024",
    "background": "transparent",
    "output_format": "png"
  }'
```

---

## 6. 이미지 편집 및 인페인팅 (Image Edits)

### A. 단일 / 다중 이미지 JSON 편집 (최대 16장)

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
    "prompt": "첫 번째 이미지의 인물 특징을 그대로 유지한 채, 두 번째 이미지의 사이버펑크 분위기와 의상으로 합성해 주세요",
    "size": "1024x1024",
    "quality": "high",
    "n": 1
  }'
```

### B. 마스크 기반 국소 편집 (Mask Inpainting)

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "image": "https://example.com/assets/my_avatar.png",
    "mask": "https://example.com/assets/mask_face.png",
    "prompt": "마스크 칠해진 눈 부위에 멋진 미래형 반사 선글라스를 자연스럽게 추가해 주세요",
    "size": "1024x1024",
    "quality": "high"
  }'
```

### C. 공식 Form-Data (로컬 파일 직접 업로드)

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -F "model=gpt-image-2.5-flare" \
  -F "image=@/path/to/my_avatar.png" \
  -F "mask=@/path/to/mask_face.png" \
  -F "prompt=마스크 영역에 선글라스를 추가해 주세요" \
  -F "size=1024x1024" \
  -F "quality=high" \
  -F "n=1"
```

---

## 7. 응답 예시 (200 OK)

### 기본 URL 반환:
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

### Base64 반환 (`"response_format": "b64_json"` 요청 시):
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
