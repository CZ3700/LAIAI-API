# WorkBuddy 연동 가이드

본 가이드는 **WorkBuddy** AI 클라이언트에 laiai 플랫폼을 연동하고 OpenAI 호환 커스텀 모델 및 고급 기능을 구성하여 활용하는 방법을 설명합니다.

---

## 1. 사전 준비

WorkBuddy를 구성하기 전에 laiai 콘솔에서 다음 정보를 확인하세요:

1. **API Base URL**: 콘솔 "토큰 관리" 상단의 기본 주소 (예: `https://api.yourdomain.com`).
2. **API Key**: "토큰 관리"에서 "API 토큰 생성"을 클릭하여 `sk-`로 시작하는 키 복사.
3. **모델 이름 (Model ID)**: "모델 광장"에서 대상 모델의 전체 ID (예: `doubao-seed-2-1-lite-260915`) 복사.

---

## 2. 연동 단계

### 1단계: 설정 열기 및 모델 관리 이동

1. WorkBuddy 클라이언트를 실행하고 좌측 메뉴의 "기능" 카테고리에서 "모델"을 클릭합니다.
2. 우측 "커스텀 모델" 영역 상단의 "모델 추가" 버튼을 클릭합니다.

![모델 설정 열기](/assets/docs/workbuddy/image1.png)

> [!NOTE]
> 추가된 모델 구성은 다음 로컬 경로에 자동 저장됩니다:  
> `%USERPROFILE%\.workbuddy\models.json`

---

### 2단계: 공급자를 "사용자 정의 (Custom)"로 선택

1. "모델 추가" 팝업창에서 공급자 드롭다운을 클릭합니다.
2. 하단의 "기타" 카테고리에서 "사용자 정의"를 선택합니다.

![사용자 정의 선택](/assets/docs/workbuddy/image2.png)

---

### 3단계: 엔드포인트, 키 및 모델 매개변수 설정

![엔드포인트 설정](/assets/docs/workbuddy/image3.png)

1. **인터페이스 주소**: 전체 대화 엔드포인트 입력:
   ```text
   https://<귀하의도메인>/v1/chat/completions
   ```
   > [!IMPORTANT]
   > Base URL 뒤에 반드시 `/v1/chat/completions`를 추가해야 합니다.

2. **API Key**: 복사한 `sk-` 토큰 키를 붙여넣습니다.
3. **연결 테스트**: "연결 테스트"를 클릭하여 "연결 성공" 메시지를 확인합니다.
4. **모델 이름**: 모델 광장에서 복사한 ID (예: `doubao-seed-2-1-lite-260915`)를 입력합니다.
5. **고급 구성**: 도구 호출(Tool Calling), 이미지 입력(Vision), 사고 모드(Thinking Mode) 등 모델 기능에 맞춰 선택합니다.
6. 우측 하단의 "저장"을 클릭합니다.

---

### 4단계: 대화창에서 모델 선택 후 사용

1. 대화 화면으로 이동합니다.
2. 입력창 우측 하단의 모델 선택 드롭다운에서 추가한 모델을 선택합니다.
3. 메시지를 전송하여 모델의 응답을 확인합니다.

![대화에서 모델 선택](/assets/docs/workbuddy/image4.png)
