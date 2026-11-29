import { countForms as forms } from './plurals';

export const ukrainianCounts = {
    'Add {count} files to the queue': forms(
        'Додати {count} файл до черги',
        'Додати {count} файли до черги',
        'Додати {count} файлів до черги',
    ),
    'Could not delete {count} files': forms(
        'Не вдалося видалити {count} файл',
        'Не вдалося видалити {count} файли',
        'Не вдалося видалити {count} файлів',
    ),
    'Could not delete {count} folders': forms(
        'Не вдалося видалити {count} папку',
        'Не вдалося видалити {count} папки',
        'Не вдалося видалити {count} папок',
    ),
    'Could not delete {count} items': forms(
        'Не вдалося видалити {count} елемент',
        'Не вдалося видалити {count} елементи',
        'Не вдалося видалити {count} елементів',
    ),
    "Couldn't upload {count} files": forms(
        'Не вдалося завантажити {count} файл',
        'Не вдалося завантажити {count} файли',
        'Не вдалося завантажити {count} файлів',
    ),
    'Imported {count} files': forms('Імпортовано {count} файл', 'Імпортовано {count} файли', 'Імпортовано {count} файлів'),
    'Move {count} items': forms('Перемістити {count} елемент', 'Перемістити {count} елементи', 'Перемістити {count} елементів'),
    'Moved {count} items to Trash': forms(
        'До кошика переміщено {count} елемент',
        'До кошика переміщено {count} елементи',
        'До кошика переміщено {count} елементів',
    ),
    'Notifications, {count} errors': forms('Сповіщення: {count} помилка', 'Сповіщення: {count} помилки', 'Сповіщення: {count} помилок'),
    'Notifications, {count} transfers in progress': forms(
        'Сповіщення: виконується {count} передавання',
        'Сповіщення: виконуються {count} передавання',
        'Сповіщення: виконується {count} передавань',
    ),
    'Notifications, {count} transfers in progress or waiting': forms(
        'Сповіщення: виконується або очікує {count} передавання',
        'Сповіщення: виконуються або очікують {count} передавання',
        'Сповіщення: виконуються або очікують {count} передавань',
    ),
    'Queued · {count} uploads ahead': forms(
        'У черзі · попереду {count} завантаження',
        'У черзі · попереду {count} завантаження',
        'У черзі · попереду {count} завантажень',
    ),
    'Select up to {count} items at a time.': forms(
        'Вибирайте не більше ніж {count} елемент за раз.',
        'Вибирайте не більше ніж {count} елементи за раз.',
        'Вибирайте не більше ніж {count} елементів за раз.',
    ),
    'Upload {count} files': forms('Завантажити {count} файл', 'Завантажити {count} файли', 'Завантажити {count} файлів'),
    '{count} archives': forms('{count} архів', '{count} архіви', '{count} архівів'),
    '{count} empty files skipped': forms(
        'Пропущено {count} порожній файл',
        'Пропущено {count} порожні файли',
        'Пропущено {count} порожніх файлів',
    ),
    "{count} empty files will be skipped (empty files can't be uploaded).": forms(
        '{count} порожній файл буде пропущено (порожні файли не можна завантажувати).',
        '{count} порожні файли буде пропущено (порожні файли не можна завантажувати).',
        '{count} порожніх файлів буде пропущено (порожні файли не можна завантажувати).',
    ),
    '{count} files': forms('{count} файл', '{count} файли', '{count} файлів'),
    "{count} files didn't upload": forms(
        'Не вдалося завантажити {count} файл',
        'Не вдалося завантажити {count} файли',
        'Не вдалося завантажити {count} файлів',
    ),
    "{count} files didn't upload to {drive}.": forms(
        'Не вдалося завантажити {count} файл на диск «{drive}».',
        'Не вдалося завантажити {count} файли на диск «{drive}».',
        'Не вдалося завантажити {count} файлів на диск «{drive}».',
    ),
    '{count} files failed': forms(
        'Не вдалося завантажити {count} файл',
        'Не вдалося завантажити {count} файли',
        'Не вдалося завантажити {count} файлів',
    ),
    "{count} files over {limit} will be skipped (Telegram's per-file limit).": forms(
        'Буде пропущено {count} файл розміром понад {limit} (ліміт Telegram на один файл).',
        'Буде пропущено {count} файли розміром понад {limit} (ліміт Telegram на один файл).',
        'Буде пропущено {count} файлів розміром понад {limit} (ліміт Telegram на один файл).',
    ),
    '{count} files selected': forms('Вибрано {count} файл', 'Вибрано {count} файли', 'Вибрано {count} файлів'),
    '{count} files skipped (same name)': forms(
        'Пропущено {count} файл (збіг імені)',
        'Пропущено {count} файли (збіг імен)',
        'Пропущено {count} файлів (збіг імен)',
    ),
    '{count} folders': forms('{count} папка', '{count} папки', '{count} папок'),
    '{count} items': forms('{count} елемент', '{count} елементи', '{count} елементів'),
    '{count} items could not be scanned and may be skipped or uploaded as-is.': forms(
        'Не вдалося перевірити {count} елемент. Його може бути пропущено або завантажено без змін.',
        'Не вдалося перевірити {count} елементи. Їх може бути пропущено або завантажено без змін.',
        'Не вдалося перевірити {count} елементів. Їх може бути пропущено або завантажено без змін.',
    ),
    '{count} items had errors': forms('Помилки в {count} елементі', 'Помилки в {count} елементах', 'Помилки в {count} елементах'),
    '{count} more files will appear here as the upload reaches them.': forms(
        'Тут з’явиться ще {count} файл, щойно почнеться його завантаження.',
        'Тут з’являться ще {count} файли, щойно почнеться їх завантаження.',
        'Тут з’явиться ще {count} файлів, щойно почнеться їх завантаження.',
    ),
    '{count} pages': forms('{count} сторінка', '{count} сторінки', '{count} сторінок'),
};
