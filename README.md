<div align="center">

<img src="docs/icon.svg" width="128" alt="MRTT">

# MRTT

**Туннель через TURN-серверы звонков VK и MAX**

![Android](https://img.shields.io/badge/Android-3DDC84?style=for-the-badge&logo=android&logoColor=white)
![Kotlin](https://img.shields.io/badge/Kotlin-7F52FF?style=for-the-badge&logo=kotlin&logoColor=white)
![Go](https://img.shields.io/badge/Go-00ADD8?style=for-the-badge&logo=go&logoColor=white)

[![Downloads](https://img.shields.io/github/downloads/ttrroyy/mrtt/total?label=downloads-total&color=brightgreen)](https://github.com/ttrroyy/mrtt/releases)

</div>

Android-клиент и сервер для туннеля через звонки. Клиент поднимает VPN на устройстве и передаёт трафик через TURN-серверы звонков VK или MAX, а сервер на VPS принимает его и выпускает в интернет. Для провайдера соединение выглядит как обычный звонок.

## Особенности

**Два режима.** В клиентском режиме приложение само входит в твой аккаунт VK или MAX. В режиме серверной привязки аккаунт VK или MAX привязывается к VPS, и тогда конфиги можно раздавать другим людям: своего аккаунта им не нужно. Доступ к TURN в этом режиме всегда идёт через DNS-туннель MDTT. В обоих режимах нет анонимной авторизации.

**Деплой сервера.** Сервер ставится на VPS прямо из приложения, после установки приложение выдаёт ссылку на подключение. Сервер MRTT 1.0 при деплое заменяется новым, его данные сохраняются в резервную копию.

При ручной установке передайте `MRTT_UPLOAD_DIR` с путём, созданным командой `mktemp -d /tmp/mrtt-deploy.XXXXXXXX`. Поместите туда серверный бинарник с именем `mrtt-server`, токен API `mrtt-admin.token` и пароль владельца `mrtt-main.password`, затем запустите `deploy.sh` от root. Приложение создаёт этот каталог автоматически.

Подписки по URL обновляются по HTTPS. При переходе со старого HTTP-адреса добавьте новый HTTPS-адрес после проверки доступности у провайдера.

**Каскад.** Трафик можно выпустить в интернет через второй VPS.

WRAP без DTLS использует новые ключи для каждого подключения. Для этого
режима при обновлении нужны свежий сервер и клиент. При обновлении
каскада обновите также его Linux-клиент и сервер выхода.

**Профили и подписки.** Ссылки `mrtt://` и подписки `mrttsub://`, группы профилей, исключения для приложений и сайтов.

При ручной подмене IP для TURN через TLS укажите `turn.example.com@192.0.2.1:5349`
в списке своих TURN-адресов. Клиент подключится к указанному IP и проверит
сертификат для `turn.example.com`. У отдельного TURN-сервера можно указать его
собственное доменное имя без `@`.

## Лицензия

[GNU GPL v3](LICENSE). Файлы с отдельными лицензионными заголовками сохраняют свои лицензии. Шрифт Geologica распространяется по [SIL Open Font License 1.1](app/src/main/assets/licenses/Geologica-OFL.txt).

## CSQTT 2.5.0 и 2.1.9

В [Releases](https://github.com/ttrroyy/mrtt/releases) сохранены сборки CSQTT 2.5.0 Legacy и 2.1.9 Legacy: клиент, сервер и деплой работают так же, как в оригинале. Они распространяются по лицензии PolyForm Noncommercial 1.0.0, см. `LICENSE` в соответствующих тегах.

## Благодарности

- [qWDTT](https://github.com/SpaceNeuroX/proxy-turn-vk-android): ядро клиента и сервера, на котором основан MRTT
- [WDTT](https://github.com/amurcanov/proxy-turn-vk-android): исходный проект, из которого вырос qWDTT
- [CSQTT](https://github.com/amurcanov/csqtt): туннель через TURN-серверы звонков VK
- [pion](https://github.com/pion): TURN, DTLS и SRTP на Go

## Обсуждение и поддержка

[Группа в Telegram](https://t.me/raw_comm)

Понравилось - ставь ⭐ репозиторию: это помогает другим найти проект.
