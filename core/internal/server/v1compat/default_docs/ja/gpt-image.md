# GPT 画像生成

本ガイドのコード例は **OpenAI Images 公式仕様**に準拠しています。OpenAI 公式パラメータおよび公式 SDK（Python / Node.js の `openai` パッケージ等）と **100% 完全互換**しており、既存コードを変更することなくそのまま呼び出せます。さらに、Web 上の画像 URL を直接指定して編集できる拡張機能にも対応しています。

公式ドキュメント参照：[画像生成 API (Generate)](https://developers.openai.com/api/reference/resources/images/methods/generate?site_locale=en)、[画像編集 API (Edit)](https://developers.openai.com/api/reference/resources/images/methods/edit?site_locale=en)。

---

## 1. 基礎エンドポイント (Endpoint)

* **テキストからの画像生成 (Generations)**: `POST https://{{domain}}/v1/images/generations`
* **画像編集・インペイント (Edits)**: `POST https://{{domain}}/v1/images/edits`
* **認証ヘッダー**: `Authorization: Bearer sk-your_token`
* **リクエスト形式**: `application/json`（推奨、画像 URL の直接指定に対応）または `multipart/form-data`（公式バイナリファイル送信）

---

## 2. 推奨モデル一覧 (Models)

| モデル ID | 特徴と位置づけ | 推奨ユースケース |
| :--- | :--- | :--- |
| `gpt-image-2.5-flare` | **推奨主力モデル**。最速のレスポンス、低コスト、高精細なディテールとプロンプト忠実度 | 本番運用のデフォルト推奨、高頻度な自動生成、リアルタイム対話型アプリ |
| `gpt-image-2.5-sunburst` | **フラッグシップ高精度モデル**。最高峰の描写力、極めて緻密な質感と複雑な構図の再現 | 商業広告、大型ポスター印刷、ハイエンド CG 制作 |
| `gpt-image-2` | 安定した互換性を持つ前世代モデル | 既存ワークフローや旧システムの互換性維持 |

---

## 3. 解像度・サイズ早見表 (Size & Aspect Ratio)

公式標準アスペクト比とカスタム寸法に対応しています。以下の解像度を直接指定可能です：

| 構図タイプ | アスペクト比 | 1K 標準 (デフォルト) | 2K 高解像度 | 4K 超高精細 (最高品質) | 主な用途 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **正方形** | `1:1` | `1024x1024` | `2048x2048` | `2880x2880` | アイコン、プロフィール画像、SNS 投稿 |
| **横長ワイド / 動画** | `16:9` | `1280x720` | `2048x1152` | `3840x2160` | PC 壁紙、動画サムネイル、プレゼン資料 |
| **縦長スマホ / ポスター** | `9:16` | `720x1280` | `1152x2048` | `2160x3840` | スマホ壁紙、ショート動画カバー、ポスター |
| **伝統的横画角** | `4:3` | `1024x768` | `2048x1536` | `3264x2448` | タブレット向け表示、標準モニター |
| **伝統的縦画角** | `3:4` | `768x1024` | `1536x2048` | `2448x3264` | EC 商品詳細、マガジン風レイアウト |
| **一眼レフ横構図** | `3:2` | `1536x1024` | `2048x1360` | `3504x2336` | 写真風グラフィック、見開きページ |
| **一眼レフ縦構図** | `2:3` | `1024x1536` | `1360x2048` | `2336x3504` | ポートレート写真、書籍表紙 |
| **シネマワイド** | `21:9` | `1344x576` | `2016x864` | `3840x1648` | ウルトラワイド壁紙、映画風パノラマ |
| **自動判定** | `auto` | プロンプトの意味に基づきモデルが最適な構図を自動判断 | - | 汎用的な生成 |

> [!TIP]
> **カスタム解像度の指定ルール**：任意の `幅x高さ`（例：`1536x864`）を指定可能です。
> 1. **16 の倍数**：幅と高さは両方とも 16 の倍数である必要があります。
> 2. **アスペクト比**：長辺と短辺の比率が `1:3` から `3:1` の範囲内であること（`0.33 <= W/H <= 3.0`）。
> 3. **総画素数**：総ピクセル数が `655,360` 〜 `8,294,400` の範囲内（最大辺 ≤ 3840）。なお `2560x1440` を超えるサイズは生成時間を要します。

---

## 4. コアリクエストパラメータ

| パラメータ | 型 | 必須 | デフォルト | 説明および設定指針 |
| :--- | :--- | :--- | :--- | :--- |
| `model` | `string` | **はい** | - | モデル ID。推奨：`gpt-image-2.5-flare`、`gpt-image-2.5-sunburst`（旧版：`gpt-image-2`） |
| `prompt` | `string` | **はい** | - | 描画したい内容、画風、ライティング、構図の詳細（最大約 32,000 文字） |
| `size` | `string` | いいえ | `auto` | 出力解像度。上記の早見表サイズ（`1024x1024`、`3840x2160` 等）またはカスタムサイズを指定 |
| `quality` | `string` | いいえ | `auto` | **画質設定**：<br>• `auto`: 自動最適化（デフォルト）；<br>• `low`: 低消費・高速（ラフ検証向け）；<br>• `medium`: バランス重視；<br>• `high`: 高品質（本番環境推奨）；<br>• `xhigh` / `max`: **GPT-Image-2.5 専用の最高画質**。光の反射や微細な質感を忠実に描画。 |
| `background` | `string` | いいえ | `auto` | **背景の透明化**：<br>• `auto`: 自動判別（デフォルト）；<br>• `transparent`: **背景を透明化**（切り抜き不要）。**`output_format="png"` または `"webp"` の指定が必須**；<br>• `opaque`: 背景を描画。 |
| `output_format` | `string` | いいえ | `png` | **画像フォーマット**：`png`（可逆圧縮・透明対応）、`webp`（高圧縮・透明対応）、`jpeg`（非可逆・透明非対応） |
| `output_compression` | `integer` | いいえ | `100` | **圧縮率**：`0` 〜 `100`（`webp` または `jpeg` のみ有効）。数値を下げるとファイル容量が軽量化 |
| `moderation` | `string` | いいえ | `auto` | **審査フィルター**：`auto`（標準フィルタ）または `low`（フィルタ緩和、美術・解剖学等の誤検知低減） |
| `n` | `integer` | いいえ | `1` | 生成枚数（`1` 〜 `10`） |
| `response_format` | `string` | いいえ | `url` | **返却形式**：`url`（ゲートウェイ管理の画像 URL）または `b64_json`（Base64 データ）。ゲートウェイが自動変換 |
| `image` | `file / string / array` | いいえ | - | **`/v1/images/edits` 専用**：参照元画像。**単一画像または複数画像（最大 16 枚）に対応**：<br>• **単一画像**：画像 URL 文字列または単一 Form-Data ファイル；<br>• **複数画像**：画像 URL 配列（例：`["https://...", "https://..."]`）または複数 Form-Data `-F "image=@file1" -F "image=@file2"`；<br>• 互換性：別名 `images` または `image_urls` 配列も完全互換。 |
| `mask` | `file / string` | いいえ | - | **`/v1/images/edits` 専用**：インペイント用マスク。アルファ透過部（Alpha=0）が再描画対象となります |

---

## 5. テキストからの画像生成 実装例 (Text-to-Image)

### A. 基本的な呼び出し (クイックスタート)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "prompt": "赤い火星の地表に立つミニマリストスタイルの宇宙飛行士、背後に広がる壮大な天の川と銀河",
    "size": "1024x1024",
    "quality": "high",
    "n": 1
  }'
```

### B. 4K 超高解像度壁紙の生成 (16:9 + 最高画質 max)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-sunburst",
    "prompt": "雨の夜のサイバーパンク都市、濡れたアスファルトに反射するネオンの光、極めて鮮明な質感",
    "size": "3840x2160",
    "quality": "max",
    "output_format": "png",
    "n": 1
  }'
```

### C. 背景透過イラストの生成 (Transparent Background)

```bash
curl -X POST https://{{domain}}/v1/images/generations \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "prompt": "立体感のあるすりガラス製のフォルダアイコン、洗練されたモダン UI デザイン、完全な透過背景、影なし",
    "size": "1024x1024",
    "background": "transparent",
    "output_format": "png"
  }'
```

---

## 6. 画像編集・部分再描画 (Image Edits)

### A. 単一・複数画像 JSON 編集（Web 画像 URL 指定、最大 16 枚）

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
    "prompt": "人物の顔の特徴を完全に維持したまま、2枚目のサイバーパンクな世界観と衣装に統合してください",
    "size": "1024x1024",
    "quality": "high",
    "n": 1
  }'
```

### B. マスクによる部分再描画 (Inpainting)

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-2.5-flare",
    "image": "https://example.com/assets/my_avatar.png",
    "mask": "https://example.com/assets/mask_face.png",
    "prompt": "マスクされた目のエリアにクールな未来風サングラスを違和感なく追加してください",
    "size": "1024x1024",
    "quality": "high"
  }'
```

### C. 公式 Form-Data（バイナリファイルの直接送信）

```bash
curl -X POST https://{{domain}}/v1/images/edits \
  -H "Authorization: Bearer sk-your_token_here" \
  -F "model=gpt-image-2.5-flare" \
  -F "image=@/path/to/my_avatar.png" \
  -F "mask=@/path/to/mask_face.png" \
  -F "prompt=マスクされた部分にサングラスを描画" \
  -F "size=1024x1024" \
  -F "quality=high" \
  -F "n=1"
```

---

## 7. レスポンス例 (200 OK)

### 標準 URL 出力：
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

### Base64 出力（`"response_format": "b64_json"` 指定時）：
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
