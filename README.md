<div align="center">

<img src="docs/icon.svg" width="128" alt="MRTT">

# MRTT (Multi-relay TURN Tunnel)

**Туннель через TURN-серверы звонков VK и MAX**

<p>
<a href="https://www.android.com"><img src="docs/badges/android.svg" alt="Android"></a>
<a href="https://kotlinlang.org"><img src="docs/badges/kotlin.svg" alt="Kotlin"></a>
<a href="https://go.dev"><img src="docs/badges/go.svg" alt="Go"></a>
<a href="https://t.me/raw_comm"><img src="docs/badges/telegram.svg" alt="Telegram"></a>
</p>

</div>

Android-клиент и сервер для туннеля через звонки. Клиент поднимает VPN на устройстве и передаёт трафик через TURN-серверы звонков VK или MAX, а сервер на VPS принимает его и выпускает в интернет. Для провайдера соединение выглядит как обычный звонок.

## Особенности

**Два режима.** В клиентском режиме приложение само входит в твой аккаунт VK или MAX. В режиме серверной привязки аккаунт VK или MAX привязывается к VPS, и тогда конфиги можно раздавать другим людям: своего аккаунта им не нужно. Доступ к TURN в этом режиме всегда идёт через DNS-туннель MDTT. В обоих режимах нет анонимной авторизации.

**Деплой сервера.** Сервер ставится на VPS прямо из приложения. После установки создайте конфиг, чтобы получить ссылку на подключение. Поддерживает ссылки `mrtt://` и подписки `mrttsub://`, группы профилей, серверная и клиентская маршрутизация, управление устройствами и трафиком.

**Каскад.** Трафик можно выпустить в интернет через второй VPS.

**Панель для VPS.** Серверами можно управлять и без телефона: [mrtt-panel](panel/README.md) ставится на VPS и даёт REST API и веб-страницу с теми же возможностями.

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
