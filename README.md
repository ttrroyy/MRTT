<div align="center">

<img src="docs/icon.svg" width="128" alt="MRTT">

# MRTT

**Туннель через TURN-серверы звонков VK и MAX**

<p>
<a href="https://www.android.com"><img src="https://img.shields.io/badge/Android-24292f?style=flat-square&logo=android&logoColor=3DDC84" alt="Android" height="26"></a>
<a href="https://kotlinlang.org"><img src="https://img.shields.io/badge/Kotlin-24292f?style=flat-square&logo=kotlin&logoColor=7F52FF" alt="Kotlin" height="26"></a>
<a href="https://go.dev"><img src="https://img.shields.io/badge/Go-24292f?style=flat-square&logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgNS41IDI0IDEzIj48cGF0aCBmaWxsPSIjMDBBREQ4IiBkPSJNMS44MTEgMTAuMjMxYy0uMDQ3IDAtLjA1OC0uMDIzLS4wMzUtLjA1OWwuMjQ2LS4zMTVjLjAyMy0uMDM1LjA4MS0uMDU4LjEyOC0uMDU4aDQuMTcyYy4wNDYgMCAuMDU4LjAzNS4wMzUuMDdsLS4xOTkuMzAzYy0uMDIzLjAzNi0uMDgyLjA3LS4xMTcuMDd6TS4wNDcgMTEuMzA2Yy0uMDQ3IDAtLjA1OS0uMDIzLS4wMzUtLjA1OGwuMjQ1LS4zMTZjLjAyMy0uMDM1LjA4Mi0uMDU4LjEyOS0uMDU4aDUuMzI4Yy4wNDcgMCAuMDcuMDM1LjA1OC4wN2wtLjA5My4yOGMtLjAxMi4wNDctLjA1OC4wNy0uMTA1LjA3em0yLjgyOCAxLjA3NWMtLjA0NyAwLS4wNTktLjAzNS0uMDM1LS4wN2wuMTYzLS4yOTJjLjAyMy0uMDM1LjA3LS4wNy4xMTctLjA3aDIuMzM3Yy4wNDcgMCAuMDcuMDM1LjA3LjA4MmwtLjAyMy4yOGMwIC4wNDctLjA0Ny4wODItLjA4Mi4wODJ6bTEyLjEyOS0yLjM2Yy0uNzM2LjE4Ny0xLjIzOS4zMjctMS45NjMuNTE0LS4xNzYuMDQ2LS4xODcuMDU4LS4zNC0uMTE3LS4xNzQtLjE5OS0uMzAzLS4zMjctLjU0OC0uNDQ0LS43MzctLjM2Mi0xLjQ1LS4yNTctMi4xMTUuMTc1LS43OTUuNTE0LTEuMjA0IDEuMjc0LTEuMTkyIDIuMjIuMDExLjkzNS42NTQgMS43MDYgMS41NzcgMS44MzUuNzk1LjEwNSAxLjQ2LS4xNzUgMS45ODctLjc3LjEwNS0uMTMuMTk4LS4yNy4zMTUtLjQzNEgxMC40N2MtLjI0NSAwLS4zMDQtLjE1Mi0uMjIyLS4zNS4xNTItLjM2Mi40MzItLjk3LjU5Ni0xLjI3NGEuMzE1LjMxNSAwIDAxLjI5Mi0uMTg3aDQuMjUzYy0uMDIzLjMxNi0uMDIzLjYzMS0uMDcuOTQ3YTQuOTgzIDQuOTgzIDAgMDEtLjk1OCAyLjI5Yy0uODQxIDEuMTEtMS45NCAxLjgtMy4zMyAxLjk4Ni0xLjE0NS4xNTItMi4yMDktLjA3LTMuMTQzLS43Ny0uODY1LS42NTUtMS4zNTYtMS41Mi0xLjQ4NC0yLjU5NS0uMTUyLTEuMjc0LjIyMi0yLjQxOS45OTMtMy40MjQuODMtMS4wODYgMS45MjgtMS43NzYgMy4yNzItMi4wMiAxLjA5OC0uMiAyLjE1LS4wNyAzLjA5Ni41NzEuNjIuNDEgMS4wNjMuOTcgMS4zNTYgMS42NDguMDcuMTA1LjAyMy4xNjQtLjExNy4ybTMuODY4IDYuNDYxYy0xLjA2NC0uMDI0LTIuMDM0LS4zMjgtMi44NTItMS4wMjlhMy42NjUgMy42NjUgMCAwMS0xLjI2Mi0yLjI1NWMtLjIxLTEuMzIuMTUyLTIuNDg5Ljk0Ny0zLjUyOS44NTMtMS4xMjIgMS44ODEtMS43MDYgMy4yNzItMS45NSAxLjE5Mi0uMjEgMi4zMTQtLjA5NSAzLjMzLjU5NS45MjMuNjMgMS40OTYgMS40ODQgMS42NDggMi42MDUuMTk4IDEuNTc4LS4yNTcgMi44NjMtMS4zNDQgMy45NjItLjc3MS43ODMtMS43MTggMS4yNzMtMi44MDUgMS40OTUtLjMxNS4wNi0uNjMuMDctLjkzNC4xMDZ6bTIuNzgtNC43MmMtLjAxMS0uMTUzLS4wMTEtLjI3LS4wMzQtLjM4Ny0uMjEtMS4xNTctMS4yNzQtMS44MS0yLjM4NC0xLjU1NC0xLjA4Ny4yNDUtMS43ODguOTM1LTIuMDQ1IDIuMDMzLS4yMS45MTIuMjM0IDEuODM1IDEuMDc1IDIuMjEuNjQzLjI4IDEuMjg1LjI0NCAxLjkwNS0uMDcuOTIzLS40OCAxLjQyNS0xLjIyOCAxLjQ4NC0yLjIzM3oiLz48L3N2Zz4=&logoSize=auto" alt="Go" height="26"></a>
<a href="https://t.me/raw_comm"><img src="https://img.shields.io/badge/Telegram-%40raw__comm-30363d?style=flat-square&logo=telegram&logoColor=26A5E4&labelColor=24292f" alt="Telegram" height="26"></a>
</p>

</div>

Android-клиент и сервер для туннеля через звонки. Клиент поднимает VPN на устройстве и передаёт трафик через TURN-серверы звонков VK или MAX, а сервер на VPS принимает его и выпускает в интернет. Для провайдера соединение выглядит как обычный звонок.

## Особенности

**Два режима.** В клиентском режиме приложение само входит в твой аккаунт VK или MAX. В режиме серверной привязки аккаунт VK или MAX привязывается к VPS, и тогда конфиги можно раздавать другим людям: своего аккаунта им не нужно. Доступ к TURN в этом режиме всегда идёт через DNS-туннель MDTT. В обоих режимах нет анонимной авторизации.

**Деплой сервера.** Сервер ставится на VPS прямо из приложения. После установки создайте конфиг, чтобы получить ссылку на подключение. Поддерживает ссылки `mrtt://` и подписки `mrttsub://`, группы профилей, серверная и клиентская маршрутизация, управление устройствами и трафиком.

**Каскад.** Трафик можно выпустить в интернет через второй VPS.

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
