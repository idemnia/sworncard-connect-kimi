# SwornCard для Kimi Code

Подключите SwornCard в локальном Kimi Code на Windows или macOS. Создайте подключение «Kimi Code» в [кабинете Idemnia](https://idemnia.ru/portal/ru/account/platforms) и скопируйте PAT.

**Вставьте в чат Kimi Code одну команду**

> Подключи SwornCard по инструкции из https://github.com/idemnia/sworncard-connect-kimi/blob/v0.1.0/SETUP.md. Открой окно ввода PAT для моей системы.

Введите PAT в отдельном окне SwornCard для Kimi Code. В нём указан сервер `https://connect.sworncard.ru/mcp`. После сохранения откройте новый чат и напишите:

> Проверь подключение и покажи, какие сервисы доступны через SwornCard.

Подключение сохраняется между чатами. Токен записывается в личный файл Kimi Code `~/.kimi-code/mcp.json` или в `mcp.json` каталога `KIMI_CODE_HOME`. На Windows утилита работает с каталогом внутри профиля пользователя. Процессы с доступом к личному файлу могут прочитать токен.

## Установка через менеджер плагинов Kimi

Отправьте в Kimi Code:

```text
/plugins install https://github.com/idemnia/sworncard-connect-kimi/releases/tag/v0.1.0
```

Подтвердите установку, откройте новый чат и напишите **«Подключи SwornCard»**. Таким же образом можно ввести новый PAT после перевыпуска. Имя первого MCP-сервера — `SwornCard`. Дополнительные подключения получают свободные имена, например `SwornCard-2`. При перевыпуске сохраняется имя существующей записи.

[Плагины Kimi Code](https://www.kimi.com/code/docs/en/kimi-code-cli/customization/plugins.html) · [Настройки MCP](https://www.kimi.com/code/docs/en/kimi-code-cli/customization/mcp)
