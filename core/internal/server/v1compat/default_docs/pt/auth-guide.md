# Primeiros passos e autenticação

Crie uma chave de API no console. Com ela, você pode consultar os modelos disponíveis e enviar a primeira solicitação.

### 1. URL base

```text
{{baseUrl}}
```

Se estiver em um ambiente local ou privado, use o endereço e a porta do seu servidor.

### 2. Autenticação

Inclua a chave no cabeçalho HTTP `Authorization` de cada solicitação.

```http
Authorization: Bearer <API_KEY>
```

Para o protocolo nativo do Google, você também pode usar o cabeçalho a seguir.

```http
X-Goog-Api-Key: <API_KEY>
```

Se o cliente não aceitar cabeçalhos personalizados, os endpoints compatíveis aceitam o parâmetro de consulta `key`. Prefira o cabeçalho para evitar que a chave apareça nos registros de URL.

### 3. Verifique o acesso

Salve a chave na variável de ambiente `API_KEY` do servidor e consulte os modelos disponíveis.

```bash
curl "{{baseUrl}}/v1/models" \
  -H "Authorization: Bearer $API_KEY"
```

Use um dos identificadores de `data[].id` como valor de `model` na solicitação de chat.

> [!IMPORTANT]
> O uso da chave é cobrado na sua conta. Não a inclua no código do navegador nem em capturas de tela.
