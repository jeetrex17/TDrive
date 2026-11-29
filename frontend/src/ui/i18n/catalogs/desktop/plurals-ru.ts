import { countForms as forms } from './plurals';

export const russianCounts = {
    'Add {count} files to the queue': forms(
        'Добавить {count} файл в очередь',
        'Добавить {count} файла в очередь',
        'Добавить {count} файлов в очередь',
    ),
    'Could not delete {count} files': forms(
        'Не удалось удалить {count} файл',
        'Не удалось удалить {count} файла',
        'Не удалось удалить {count} файлов',
    ),
    'Could not delete {count} folders': forms(
        'Не удалось удалить {count} папку',
        'Не удалось удалить {count} папки',
        'Не удалось удалить {count} папок',
    ),
    'Could not delete {count} items': forms(
        'Не удалось удалить {count} элемент',
        'Не удалось удалить {count} элемента',
        'Не удалось удалить {count} элементов',
    ),
    "Couldn't upload {count} files": forms(
        'Не удалось загрузить {count} файл',
        'Не удалось загрузить {count} файла',
        'Не удалось загрузить {count} файлов',
    ),
    'Imported {count} files': forms('Импортирован {count} файл', 'Импортировано {count} файла', 'Импортировано {count} файлов'),
    'Move {count} items': forms('Переместить {count} элемент', 'Переместить {count} элемента', 'Переместить {count} элементов'),
    'Moved {count} items to Trash': forms(
        'В корзину перемещён {count} элемент',
        'В корзину перемещено {count} элемента',
        'В корзину перемещено {count} элементов',
    ),
    'Notifications, {count} errors': forms('Уведомления: {count} ошибка', 'Уведомления: {count} ошибки', 'Уведомления: {count} ошибок'),
    'Notifications, {count} transfers in progress': forms(
        'Уведомления: выполняется {count} передача',
        'Уведомления: выполняются {count} передачи',
        'Уведомления: выполняется {count} передач',
    ),
    'Notifications, {count} transfers in progress or waiting': forms(
        'Уведомления: выполняется или ожидает {count} передача',
        'Уведомления: выполняются или ожидают {count} передачи',
        'Уведомления: выполняются или ожидают {count} передач',
    ),
    'Queued · {count} uploads ahead': forms(
        'В очереди · впереди {count} загрузка',
        'В очереди · впереди {count} загрузки',
        'В очереди · впереди {count} загрузок',
    ),
    'Select up to {count} items at a time.': forms(
        'Выбирайте не более {count} элемента за раз.',
        'Выбирайте не более {count} элементов за раз.',
        'Выбирайте не более {count} элементов за раз.',
    ),
    'Upload {count} files': forms('Загрузить {count} файл', 'Загрузить {count} файла', 'Загрузить {count} файлов'),
    '{count} archives': forms('{count} архив', '{count} архива', '{count} архивов'),
    '{count} empty files skipped': forms('Пропущен {count} пустой файл', 'Пропущено {count} пустых файла', 'Пропущено {count} пустых файлов'),
    "{count} empty files will be skipped (empty files can't be uploaded).": forms(
        'Будет пропущен {count} пустой файл (пустые файлы нельзя загружать).',
        'Будет пропущено {count} пустых файла (пустые файлы нельзя загружать).',
        'Будет пропущено {count} пустых файлов (пустые файлы нельзя загружать).',
    ),
    '{count} files': forms('{count} файл', '{count} файла', '{count} файлов'),
    "{count} files didn't upload": forms(
        'Не удалось загрузить {count} файл',
        'Не удалось загрузить {count} файла',
        'Не удалось загрузить {count} файлов',
    ),
    "{count} files didn't upload to {drive}.": forms(
        'Не удалось загрузить {count} файл на диск «{drive}».',
        'Не удалось загрузить {count} файла на диск «{drive}».',
        'Не удалось загрузить {count} файлов на диск «{drive}».',
    ),
    '{count} files failed': forms(
        'Не удалось загрузить {count} файл',
        'Не удалось загрузить {count} файла',
        'Не удалось загрузить {count} файлов',
    ),
    "{count} files over {limit} will be skipped (Telegram's per-file limit).": forms(
        'Будет пропущен {count} файл размером более {limit} (ограничение Telegram на один файл).',
        'Будет пропущено {count} файла размером более {limit} (ограничение Telegram на один файл).',
        'Будет пропущено {count} файлов размером более {limit} (ограничение Telegram на один файл).',
    ),
    '{count} files selected': forms('Выбран {count} файл', 'Выбрано {count} файла', 'Выбрано {count} файлов'),
    '{count} files skipped (same name)': forms(
        'Пропущен {count} файл (совпадение имени)',
        'Пропущено {count} файла (совпадение имён)',
        'Пропущено {count} файлов (совпадение имён)',
    ),
    '{count} folders': forms('{count} папка', '{count} папки', '{count} папок'),
    '{count} items': forms('{count} элемент', '{count} элемента', '{count} элементов'),
    '{count} items could not be scanned and may be skipped or uploaded as-is.': forms(
        'Не удалось проверить {count} элемент. Он может быть пропущен или загружен без изменений.',
        'Не удалось проверить {count} элемента. Они могут быть пропущены или загружены без изменений.',
        'Не удалось проверить {count} элементов. Они могут быть пропущены или загружены без изменений.',
    ),
    '{count} items had errors': forms('Ошибки в {count} элементе', 'Ошибки в {count} элементах', 'Ошибки в {count} элементах'),
    '{count} more files will appear here as the upload reaches them.': forms(
        'Ещё {count} файл появится здесь, когда начнётся его загрузка.',
        'Ещё {count} файла появятся здесь, когда начнётся их загрузка.',
        'Ещё {count} файлов появятся здесь, когда начнётся их загрузка.',
    ),
    '{count} pages': forms('{count} страница', '{count} страницы', '{count} страниц'),
};
