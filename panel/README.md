# Панель MRTT: API и веб-страница для VPS

`mrtt-panel` ставится на VPS и управляет серверами MRTT запросами или из браузера. Веб-страница повторяет раздел «Серверы» в приложении: конфиги, подписки, аккаунты, каскад, маршрутизация, исходящие, мониторинг, установка и обновление MRTT на других VPS по SSH.

Панель и приложение работают с одними и теми же серверами. Уже установленный MRTT панель подхватывает как есть: ключ сервера не меняется, приложение продолжает работать.

## Установка

Нужен VPS с systemd (amd64, arm64 или armv7) и права root. Возьмите `mrtt-panel-install.sh` и `mrtt-panel-linux-<архитектура>` из [Releases](https://github.com/ttrroyy/MRTT/releases) или из файлов сборки «VPS panel» в Actions, положите в один каталог на VPS и запустите:

```bash
bash mrtt-panel-install.sh
```

Если файла панели рядом нет, скрипт скачает его из последнего релиза. Сам VPS сразу появится в списке серверов, а установщик покажет ключ доступа. Ключ виден один раз.

По умолчанию панель слушает только `127.0.0.1:56010`. Чтобы открыть её на своём компьютере, поднимите SSH-туннель и зайдите на <http://127.0.0.1:56010>:

```bash
ssh -L 56010:127.0.0.1:56010 root@IP_ВАШЕГО_VPS
```

Чтобы открыть панель в интернет, запустите установщик с `--public`. Она будет работать по HTTPS со своим сертификатом, его отпечаток покажет установщик. Свой сертификат можно положить в `/etc/mrtt-panel/cert.pem` и `key.pem`, затем выполнить `systemctl restart mrtt-panel`.

| Команда | Что делает |
|---|---|
| `bash mrtt-panel-install.sh --public` | открыть по HTTPS |
| `bash mrtt-panel-install.sh --private` | снова только 127.0.0.1 |
| `bash mrtt-panel-install.sh --port 8443` | другой порт |
| `bash mrtt-panel-install.sh` | обновить, настройки сохранятся |
| `bash mrtt-panel-install.sh uninstall --purge` | удалить вместе с данными |
| `mrtt-panel token create имя [full\|read]` | новый ключ: полный или только для просмотра |
| `mrtt-panel token list`, `mrtt-panel token revoke ID` | список и отзыв ключей |

## API

Адрес методов: `/api/v1`, ключ в заголовке `Authorization: Bearer mrtt_…`. Полное описание в формате OpenAPI: [openapi.json](openapi.json), в работающей панели это `/api/v1/openapi.json`. Его можно открыть в Swagger UI, Postman или Insomnia.

```bash
API=http://127.0.0.1:56010/api/v1
AUTH="Authorization: Bearer mrtt_ВАШ_КЛЮЧ"

# Список серверов
curl -H "$AUTH" $API/servers

# Установить MRTT и следить за задачей
curl -H "$AUTH" -X POST $API/servers/ID_СЕРВЕРА/install
curl -H "$AUTH" $API/jobs/ID_ЗАДАЧИ

# Конфиг на 30 дней для двух устройств; ссылка в поле link
curl -H "$AUTH" -d '{"label":"Иван","days":30,"max_devices":2}' $API/servers/ID_СЕРВЕРА/configs

# Отключить конфиг, продлить на 30 дней, удалить
curl -H "$AUTH" -X PATCH -d '{"enabled":false}' $API/servers/ID_СЕРВЕРА/configs/ID_КОНФИГА
curl -H "$AUTH" -X PATCH -d '{"days":30}' $API/servers/ID_СЕРВЕРА/configs/ID_КОНФИГА
curl -H "$AUTH" -X DELETE $API/servers/ID_СЕРВЕРА/configs/ID_КОНФИГА
```

Ошибка приходит с кодом HTTP и телом `{"error":{"code":"not_installed","message":"…"}}`. Код постоянный, его можно проверять в программе.

Другой VPS добавляется по SSH. На первое подключение панель отвечает `409 host_key_unknown` с отпечатком сервера: сверьте его и подтвердите.

```bash
curl -H "$AUTH" -d '{"name":"Frankfurt","host":"192.0.2.10","ssh_password":"…"}' $API/servers
curl -H "$AUTH" -X POST $API/servers/ID_СЕРВЕРА/connect
curl -H "$AUTH" -d '{"fingerprint":"SHA256:…"}' $API/servers/ID_СЕРВЕРА/host-key
```

## Безопасность

- Ключ с полным доступом даёт root на всех добавленных VPS. Храните его как пароль, для мониторинга создавайте ключ `read`.
- Доступ по SSH и ключи серверов лежат в `/etc/mrtt-panel`, читать их может только root. Ключи API хранятся в виде хешей.
- Данные входа в аккаунты передаются на сервер и в панели не сохраняются.
- Для страны сервера панель, как и приложение, один раз спрашивает ipapi.co по его IP. Флаги браузер загружает с flagcdn.com.

## Сборка

```bash
bash scripts/build-panel.sh        # все архитектуры, результат в dist/panel
bash scripts/build-panel.sh amd64  # только одна
go test ./panel
```
