package com.mrtt.client

/**
 * Готовые списки российских сайтов для обхода VPN. Источник — MRTT-V2 (GPL-3.0):
 * только проверенные домены из приложения, без загрузки из сети. Большие категории
 * добавляются правилами geosite: и geoip:.
 */
internal object RuDomainLists {
    class Preset(val name: String, val description: String, list: String) {
        val domains: List<String> = list.split(Regex("\\s+")).filter(String::isNotEmpty)
    }

    val presets: List<Preset> = listOf(
        Preset("Основные RU-сайты", "Госуслуги, банки, Яндекс, VK, MAX, Ozon, WB, Авито, операторы, доставка и СМИ", """
            gosuslugi.ru esia.gosuslugi.ru gu-st.ru mos.ru nalog.gov.ru gov.ru sfr.gov.ru fssp.gov.ru
            emias.mos.ru emias.info sberbank.ru online.sberbank.ru sber.ru id.sber.ru tbank.ru tinkoff.ru
            vtb.ru online.vtb.ru alfabank.ru gazprombank.ru raiffeisen.ru sovcombank.ru psbank.ru rshb.ru
            pochtabank.ru bank.ozon.ru finance.ozon.ru mtsbank.ru mkb.ru yoomoney.ru nspk.ru sbp.nspk.ru
            mironline.ru cbr.ru banki.ru yandex.ru ya.ru id.yandex.ru passport.yandex.ru mail.yandex.ru
            disk.yandex.ru music.yandex.ru maps.yandex.ru taxi.yandex.ru go.yandex.ru market.yandex.ru
            eda.yandex.ru lavka.yandex.ru pay.yandex.ru bank.yandex.ru pogoda.yandex.ru kinopoisk.ru
            yastatic.net yandex.net vk.com vk.ru id.vk.com api.vk.com vk.me userapi.com vk-cdn.net
            cdn-vk.net vkvideo.ru vkplay.ru max.ru web.max.ru api.max.ru oneme.ru ok.ru okcdn.ru mycdn.me
            mail.ru e.mail.ru cloud.mail.ru imgsmail.ru rustore.ru dzen.ru rutube.ru rtbcdn.ru rambler.ru
            ozon.ru api.ozon.ru ozone.ru ir.ozone.ru ozonusercontent.com wildberries.ru wb.ru wbstatic.net
            wbcontent.net wbbasket.ru megamarket.ru avito.ru avito.st youla.ru mts.ru lk.mts.ru megafon.ru
            lk.megafon.ru beeline.ru t2.ru tele2.ru yota.ru rt.ru rostelecom.ru dom.ru mgts.ru dns-shop.ru
            mvideo.ru eldorado.ru citilink.ru lamoda.ru goldapple.ru letu.ru sportmaster.ru detmir.ru
            lemanapro.ru vseinstrumenti.ru magnit.ru 5ka.ru perekrestok.ru vkusvill.ru samokat.ru kuper.ru
            dodopizza.ru vkusnoitochka.ru apteka.ru zdravcity.ru eapteka.ru pochta.ru cdek.ru boxberry.ru
            5post.ru dellin.ru 2gis.ru rzd.ru aeroflot.ru s7.ru uralairlines.ru tutu.ru aviasales.ru
            ostrovok.ru sutochno.ru mosmetro.ru transport.mos.ru auto.ru drom.ru drive2.ru gismeteo.ru
            ivi.ru wink.ru kion.ru start.ru smotrim.ru 1tv.ru ntv.ru matchtv.ru litres.ru chitai-gorod.ru
            ria.ru rbc.ru tass.ru lenta.ru gazeta.ru kommersant.ru iz.ru kp.ru interfax.ru rg.ru pikabu.ru
            dtf.ru vc.ru 4pda.to sports.ru hh.ru hhcdn.ru superjob.ru profi.ru cian.ru domclick.ru kontur.ru
            1c.ru reg.ru timeweb.ru selectel.ru dnevnik.ru uchi.ru sdamgia.ru kaspersky.ru drweb.ru
        """),
        Preset("Госуслуги и гос. сайты", "Госуслуги, ФНС, СФР, суды, ЕМИАС и региональные порталы РФ", """
            gosuslugi.ru esia.gosuslugi.ru gu-st.ru mos.ru nalog.gov.ru gov.ru government.ru kremlin.ru
            sfr.gov.ru pfr.gov.ru fssp.gov.ru emias.mos.ru emias.info gorzdrav.spb.ru customs.ru
            rosreestr.gov.ru rospotrebnadzor.ru roskomnadzor.gov.ru xn--b1aew.xn--p1ai xn--90adear.xn--p1ai
            pochta.ru rzd.ru
        """),
        Preset("Банки и финансы", "Российские банки, СБП, МИР и финансовые сервисы", """
            sberbank.ru online.sberbank.ru sber.ru tbank.ru tinkoff.ru vtb.ru online.vtb.ru alfabank.ru
            gazprombank.ru raiffeisen.ru sovcombank.ru psbank.ru rshb.ru open.ru pochtabank.ru bank.ozon.ru
            finance.ozon.ru bank.yandex.ru pay.yandex.ru mtsbank.ru mkb.ru otpbank.ru bspb.ru akbars.ru
            uralsib.ru rsb.ru rencredit.ru yoomoney.ru nspk.ru sbp.nspk.ru mironline.ru mirpayonline.ru
            cbr.ru moex.ru banki.ru sravni.ru bcs.ru finam.ru
        """),
        Preset("VK, MAX, ОК, Mail", "ВКонтакте, MAX, Одноклассники, Почта Mail.ru, RuStore, Дзен", """
            vk.com vk.ru m.vk.com id.vk.com api.vk.com login.vk.ru vk.me vk.cc vkvideo.ru vkplay.ru
            userapi.com vk-cdn.net cdn-vk.net vkuser.net vkuservideo.net vkuseraudio.com max.ru web.max.ru
            api.max.ru oneme.ru ok.ru apiok.ru odnoklassniki.ru okcdn.ru mycdn.me mail.ru e.mail.ru
            cloud.mail.ru id.mail.ru imgsmail.ru rustore.ru dzen.ru dzeninfra.ru rutube.ru rtbcdn.ru
            rambler.ru sferum.ru myteam.mail.ru
        """),
        Preset("Яндекс", "Поиск, Почта, Диск, Музыка, Карты, Такси, Маркет, Еда, Кинопоиск", """
            yandex.ru ya.ru id.yandex.ru passport.yandex.ru mail.yandex.ru disk.yandex.ru music.yandex.ru
            maps.yandex.ru taxi.yandex.ru go.yandex.ru market.yandex.ru eda.yandex.ru lavka.yandex.ru
            pay.yandex.ru bank.yandex.ru plus.yandex.ru pogoda.yandex.ru translate.yandex.ru alice.yandex.ru
            cloud.yandex.ru kinopoisk.ru hd.kinopoisk.ru yastatic.net yandex.net yandexcloud.net
        """),
        Preset("Сбер", "СберБанк, Сбер ID, Мегамаркет, Купер, Самокат, Домклик, 2ГИС", """
            sberbank.ru online.sberbank.ru sber.ru id.sber.ru megamarket.ru kuper.ru sbermarket.ru
            samokat.ru sbermobile.ru sbercloud.ru sberhealth.ru eapteka.ru domclick.ru 2gis.ru sberauto.ru
            sberdevices.ru sberlogistics.ru okko.ru sberbank-ins.ru
        """),
        Preset("Ozon", "Ozon, Ozon Банк, Ozon Seller и медиа-CDN", """
            ozon.ru api.ozon.ru bank.ozon.ru finance.ozon.ru seller.ozon.ru ozone.ru ir.ozone.ru
            cdn1.ozone.ru o3.ru ozonusercontent.com
        """),
        Preset("Wildberries", "Wildberries, WB и серверы изображений", """
            wildberries.ru wb.ru seller.wildberries.ru wbbasket.ru wbstatic.net wbcontent.net rwb.ru
            paywb.ru geobasket.ru
        """),
        Preset("Авито и Юла", "Объявления и сервисы Авито / Юла", """
            avito.ru m.avito.ru avito.st youla.ru
        """),
        Preset("Операторы и связь", "МТС, МегаФон, Билайн, t2, Yota, Ростелеком, Дом.ру, МГТС", """
            mts.ru login.mts.ru lk.mts.ru megafon.ru lk.megafon.ru beeline.ru t2.ru tele2.ru yota.ru
            sbermobile.ru rt.ru rostelecom.ru onlime.ru dom.ru domru.ru ertelecom.ru mgts.ru ttk.ru akado.ru
            wink.ru
        """),
        Preset("Магазины и доставка", "DNS, М.Видео, Магнит, Пятёрочка, аптеки, Почта, СДЭК", """
            dns-shop.ru mvideo.ru eldorado.ru citilink.ru regard.ru lamoda.ru goldapple.ru letu.ru
            rivegauche.ru sportmaster.ru detmir.ru lemanapro.ru obi.ru petrovich.ru vseinstrumenti.ru
            magnit.ru 5ka.ru perekrestok.ru vkusvill.ru samokat.ru kuper.ru auchan.ru metro-cc.ru dixy.ru
            krasnoeibeloe.ru dodopizza.ru rostics.ru vkusnoitochka.ru burgerkingrus.ru apteka.ru
            zdravcity.ru eapteka.ru rigla.ru 366.ru pochta.ru cdek.ru boxberry.ru dpd.ru dellin.ru pecom.ru
            5post.ru chitai-gorod.ru labirint.ru litres.ru
        """),
        Preset("Видео, ТВ и музыка", "Кинопоиск, Rutube, VK Видео, Иви, Wink, KION, Start, Смотрим", """
            kinopoisk.ru rutube.ru rtbcdn.ru vkvideo.ru ivi.ru wink.ru kion.ru start.ru okko.ru smotrim.ru
            1tv.ru ntv.ru matchtv.ru tnt-online.ru ctc.ru music.yandex.ru dzen.ru
        """),
        Preset("Транспорт, карты, авто", "2ГИС, РЖД, авиабилеты, метро, Авто.ру, Дром, погода", """
            2gis.ru maps.yandex.ru rzd.ru pass.rzd.ru aeroflot.ru s7.ru uralairlines.ru utair.ru tutu.ru
            aviasales.ru onetwotrip.ru ostrovok.ru sutochno.ru mosmetro.ru transport.mos.ru avtodor-tr.ru
            delimobil.ru belkacar.ru citydrive.ru whoosh-bike.ru auto.ru drom.ru drive2.ru exist.ru emex.ru
            autodoc.ru gismeteo.ru
        """),
        Preset("Новости и форумы", "Российские СМИ, IT-издания, Пикабу, DTF, VC, 4PDA", """
            ria.ru rbc.ru tass.ru lenta.ru gazeta.ru kommersant.ru vedomosti.ru iz.ru kp.ru aif.ru mk.ru
            rg.ru interfax.ru fontanka.ru rambler.ru sports.ru sport-express.ru pikabu.ru dtf.ru vc.ru
            4pda.to 3dnews.ru ixbt.ru ferra.ru cnews.ru opennet.ru
        """),
        Preset("Работа, учёба, мед.", "HeadHunter, Циан, ЕМИАС, Инвитро, Дневник.ру, Контур, хостинг РФ", """
            hh.ru hhcdn.ru superjob.ru rabota.ru zarplata.ru profi.ru cian.ru domclick.ru emias.mos.ru
            emias.info gorzdrav.spb.ru medsi.ru invitro.ru gemotest.ru helix.ru prodoctorov.ru dnevnik.ru
            uchi.ru foxford.ru resh.edu.ru sdamgia.ru fipi.ru skillbox.ru gb.ru netology.ru
            practicum.yandex.ru kontur.ru diadoc.ru 1c.ru reg.ru nic.ru timeweb.ru selectel.ru beget.ru
        """),
    )
}
