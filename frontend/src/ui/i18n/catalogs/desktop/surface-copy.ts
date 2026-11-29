import { get } from 'svelte/store';
import { desktopLocale, englishCopy, type DesktopValues } from '../../desktop-copy';
import type { Locale } from '../../messages';

type MenuCopy = readonly [
    open: string,
    moveTo: string,
    copyFiles: string,
    uploadFilesHere: string,
    uploadFolderHere: string,
    deleteItems: string,
    copyInvite: string,
    copyApproval: string,
    leaveDrive: string,
    checkNow: string,
    removeRequest: string,
];

type VideoCopy = readonly [
    exitFullscreen: string,
    hideFinish: string,
    hideFinishIfPaused: string,
    endsAt: string,
    endUnavailable: string,
    timelineKnown: string,
    timelineUnknown: string,
];

const menuCopy = {
    en: ['Open', 'Move to', 'Copy {count} files to My Drive', 'Upload files to this folder', 'Upload folder to this folder', 'Delete {count} items',
        'Copy invite link', 'Copy approval link', 'Leave drive', 'Check now', 'Remove request'],
    ar: ['فتح', 'نقل إلى', 'نسخ الملفات المحددة ({count}) إلى ملفاتي', 'رفع ملفات إلى هذا المجلد', 'رفع مجلد إلى هذا المجلد', 'حذف العناصر المحددة ({count})',
        'نسخ رابط الدعوة', 'نسخ رابط طلب الموافقة', 'مغادرة مساحة التخزين', 'التحقق الآن', 'إزالة الطلب'],
    bn: ['খুলুন', 'গন্তব্য বেছে নিন', 'নির্বাচিত ফাইলগুলো ({count}) আমার ড্রাইভে কপি করুন', 'এই ফোল্ডারে ফাইল আপলোড করুন', 'এই ফোল্ডারে একটি ফোল্ডার আপলোড করুন', 'নির্বাচিত আইটেমগুলো ({count}) মুছুন',
        'আমন্ত্রণের লিংক কপি করুন', 'অনুমোদনের লিংক কপি করুন', 'ড্রাইভ ছেড়ে যান', 'এখনই পরীক্ষা করুন', 'অনুরোধ সরান'],
    de: ['Öffnen', 'Verschieben nach', '{count} Dateien in meine Ablage kopieren', 'Dateien in diesen Ordner hochladen', 'Ordner in diesen Ordner hochladen', '{count} Elemente löschen',
        'Einladungslink kopieren', 'Link zur Beitrittsanfrage kopieren', 'Laufwerk verlassen', 'Jetzt prüfen', 'Anfrage entfernen'],
    es: ['Abrir', 'Mover a', 'Copiar {count} archivos a Mi unidad', 'Subir archivos a esta carpeta', 'Subir una carpeta a esta carpeta', 'Eliminar {count} elementos',
        'Copiar enlace de invitación', 'Copiar enlace para solicitar acceso', 'Salir de la unidad', 'Comprobar ahora', 'Quitar solicitud'],
    fa: ['باز کردن', 'انتقال به', 'کپی فایل‌های انتخاب‌شده ({count}) در درایو من', 'بارگذاری فایل‌ها در این پوشه', 'بارگذاری یک پوشه در این پوشه', 'حذف موارد انتخاب‌شده ({count})',
        'کپی پیوند دعوت', 'کپی پیوند درخواست تأیید', 'ترک درایو', 'اکنون بررسی کن', 'حذف درخواست'],
    fr: ['Ouvrir', 'Déplacer vers', 'Copier {count} fichiers dans Mon espace', 'Importer des fichiers dans ce dossier', 'Importer un dossier dans ce dossier', 'Supprimer {count} éléments',
        'Copier le lien d’invitation', 'Copier le lien de demande d’accès', 'Quitter le lecteur', 'Vérifier maintenant', 'Retirer la demande'],
    he: ['פתיחה', 'העברה אל', 'העתקת הקבצים שנבחרו ({count}) לכונן שלי', 'העלאת קבצים לתיקייה זו', 'העלאת תיקייה לתיקייה זו', 'מחיקת הפריטים שנבחרו ({count})',
        'העתקת קישור להזמנה', 'העתקת קישור לבקשת אישור', 'יציאה מהכונן', 'בדיקה עכשיו', 'הסרת הבקשה'],
    hi: ['खोलें', 'किसी और जगह ले जाएँ', '{count} फ़ाइलें मेरी ड्राइव में कॉपी करें', 'इस फ़ोल्डर में फ़ाइलें अपलोड करें', 'इस फ़ोल्डर में एक फ़ोल्डर अपलोड करें', '{count} आइटम हटाएँ',
        'आमंत्रण लिंक कॉपी करें', 'मंज़ूरी माँगने वाला लिंक कॉपी करें', 'ड्राइव छोड़ें', 'अभी जाँचें', 'अनुरोध हटाएँ'],
    id: ['Buka', 'Pindahkan ke', 'Salin {count} berkas ke Drive Saya', 'Unggah berkas ke folder ini', 'Unggah folder ke folder ini', 'Hapus {count} item',
        'Salin tautan undangan', 'Salin tautan permintaan persetujuan', 'Tinggalkan drive', 'Periksa sekarang', 'Hapus permintaan'],
    it: ['Apri', 'Sposta in', 'Copia {count} file nella mia unità', 'Carica file in questa cartella', 'Carica una cartella in questa cartella', 'Elimina {count} elementi',
        'Copia il link di invito', 'Copia il link per richiedere l’accesso', 'Abbandona l’unità', 'Verifica ora', 'Rimuovi richiesta'],
    ja: ['開く', '移動先を選択', '{count} 個のファイルをマイドライブにコピー', 'このフォルダーにファイルをアップロード', 'このフォルダーにフォルダーをアップロード', '{count} 件の項目を削除',
        '招待リンクをコピー', '承認リクエスト用リンクをコピー', 'ドライブから退出', '今すぐ確認', 'リクエストを取り消す'],
    ko: ['열기', '이동할 위치 선택', '파일 {count}개를 내 드라이브로 복사', '이 폴더에 파일 업로드', '이 폴더에 폴더 업로드', '항목 {count}개 삭제',
        '초대 링크 복사', '승인 요청 링크 복사', '드라이브 나가기', '지금 확인', '요청 삭제'],
    nl: ['Openen', 'Verplaatsen naar', '{count} bestanden naar Mijn schijf kopiëren', 'Bestanden uploaden naar deze map', 'Een map uploaden naar deze map', '{count} items verwijderen',
        'Uitnodigingslink kopiëren', 'Link voor een toegangsverzoek kopiëren', 'Schijf verlaten', 'Nu controleren', 'Verzoek verwijderen'],
    pl: ['Otwórz', 'Przenieś do', 'Skopiuj na mój dysk ({count})', 'Prześlij pliki do tego folderu', 'Prześlij folder do tego folderu', 'Usuń zaznaczone ({count})',
        'Skopiuj link z zaproszeniem', 'Skopiuj link do prośby o dostęp', 'Opuść dysk', 'Sprawdź teraz', 'Usuń prośbę'],
    'pt-BR': ['Abrir', 'Mover para', 'Copiar {count} arquivos para Meu Drive', 'Enviar arquivos para esta pasta', 'Enviar uma pasta para esta pasta', 'Excluir {count} itens',
        'Copiar link do convite', 'Copiar link para solicitar acesso', 'Sair do drive', 'Verificar agora', 'Remover solicitação'],
    'pt-PT': ['Abrir', 'Mover para', 'Copiar {count} ficheiros para A minha unidade', 'Carregar ficheiros para esta pasta', 'Carregar uma pasta para esta pasta', 'Eliminar {count} itens',
        'Copiar ligação do convite', 'Copiar ligação para pedir acesso', 'Sair da unidade', 'Verificar agora', 'Remover pedido'],
    ru: ['Открыть', 'Переместить в', 'Скопировать на Мой диск ({count})', 'Загрузить файлы в эту папку', 'Загрузить папку в эту папку', 'Удалить выбранное ({count})',
        'Копировать ссылку-приглашение', 'Копировать ссылку для запроса доступа', 'Покинуть диск', 'Проверить сейчас', 'Удалить запрос'],
    th: ['เปิด', 'ย้ายไปที่', 'คัดลอกไฟล์ {count} รายการไปยังไดรฟ์ของฉัน', 'อัปโหลดไฟล์ไปยังโฟลเดอร์นี้', 'อัปโหลดโฟลเดอร์ไปยังโฟลเดอร์นี้', 'ลบ {count} รายการ',
        'คัดลอกลิงก์เชิญ', 'คัดลอกลิงก์ขออนุมัติ', 'ออกจากไดรฟ์', 'ตรวจสอบตอนนี้', 'ลบคำขอ'],
    tr: ['Aç', 'Şuraya taşı', '{count} dosyayı Sürücüm’e kopyala', 'Bu klasöre dosya yükle', 'Bu klasöre klasör yükle', '{count} öğeyi sil',
        'Davet bağlantısını kopyala', 'Onay isteği bağlantısını kopyala', 'Sürücüden ayrıl', 'Şimdi denetle', 'İsteği kaldır'],
    uk: ['Відкрити', 'Перемістити до', 'Скопіювати на Мій диск ({count})', 'Завантажити файли в цю папку', 'Завантажити папку в цю папку', 'Видалити вибране ({count})',
        'Копіювати посилання-запрошення', 'Копіювати посилання для запиту доступу', 'Покинути диск', 'Перевірити зараз', 'Видалити запит'],
    ur: ['کھولیں', 'منتقل کریں', 'منتخب فائلیں ({count}) میری ڈرائیو میں کاپی کریں', 'اس فولڈر میں فائلیں اپ لوڈ کریں', 'اس فولڈر میں ایک فولڈر اپ لوڈ کریں', 'منتخب آئٹمز ({count}) حذف کریں',
        'دعوت کا لنک کاپی کریں', 'منظوری کی درخواست کا لنک کاپی کریں', 'ڈرائیو چھوڑیں', 'ابھی چیک کریں', 'درخواست ہٹائیں'],
    vi: ['Mở', 'Di chuyển đến', 'Sao chép {count} tệp vào Drive của tôi', 'Tải tệp lên thư mục này', 'Tải một thư mục lên thư mục này', 'Xóa {count} mục',
        'Sao chép liên kết mời', 'Sao chép liên kết yêu cầu phê duyệt', 'Rời khỏi ổ đĩa', 'Kiểm tra ngay', 'Xóa yêu cầu'],
    'zh-CN': ['打开', '移动到', '将 {count} 个文件复制到我的云盘', '将文件上传到此文件夹', '将文件夹上传到此文件夹', '删除 {count} 个项目',
        '复制邀请链接', '复制申请加入链接', '退出云盘', '立即检查', '移除请求'],
    'zh-TW': ['開啟', '移動到', '將 {count} 個檔案複製到我的雲端硬碟', '將檔案上傳到此資料夾', '將資料夾上傳到此資料夾', '刪除 {count} 個項目',
        '複製邀請連結', '複製申請加入連結', '退出雲端硬碟', '立即檢查', '移除請求'],
} satisfies Record<Locale, MenuCopy>;

type SourceMenuCopy = readonly [
    openInTelegram: string,
    removeSource: string,
    saveFiles: string,
    select: string,
    downloadItems: string,
];

const sourceMenuCopy = {
    en: ['Open in Telegram', 'Remove from TDrive', 'Save {count} files to My Drive', 'Select', 'Download {count} items'],
    ar: ['فتح في Telegram', 'إزالة من TDrive', 'حفظ الملفات المحددة ({count}) في ملفاتي', 'تحديد', 'تنزيل العناصر المحددة ({count})'],
    bn: ['Telegram-এ খুলুন', 'TDrive থেকে সরান', 'নির্বাচিত ফাইলগুলো ({count}) আমার ড্রাইভে সংরক্ষণ করুন', 'নির্বাচন করুন', 'নির্বাচিত আইটেমগুলো ({count}) ডাউনলোড করুন'],
    de: ['In Telegram öffnen', 'Aus TDrive entfernen', '{count} Dateien in meine Ablage speichern', 'Auswählen', '{count} Elemente herunterladen'],
    es: ['Abrir en Telegram', 'Quitar de TDrive', 'Guardar {count} archivos en Mi unidad', 'Seleccionar', 'Descargar {count} elementos'],
    fa: ['باز کردن در Telegram', 'حذف از TDrive', 'ذخیرهٔ فایل‌های انتخاب‌شده ({count}) در درایو من', 'انتخاب', 'دانلود موارد انتخاب‌شده ({count})'],
    fr: ['Ouvrir dans Telegram', 'Retirer de TDrive', 'Enregistrer {count} fichiers dans Mon espace', 'Sélectionner', 'Télécharger {count} éléments'],
    he: ['פתיחה ב־Telegram', 'הסרה מ־TDrive', 'שמירת הקבצים שנבחרו ({count}) בכונן שלי', 'בחירה', 'הורדת הפריטים שנבחרו ({count})'],
    hi: ['Telegram में खोलें', 'TDrive से हटाएँ', '{count} फ़ाइलें मेरी ड्राइव में सहेजें', 'चुनें', '{count} आइटम डाउनलोड करें'],
    id: ['Buka di Telegram', 'Hapus dari TDrive', 'Simpan {count} berkas ke Drive Saya', 'Pilih', 'Unduh {count} item'],
    it: ['Apri in Telegram', 'Rimuovi da TDrive', 'Salva {count} file nella mia unità', 'Seleziona', 'Scarica {count} elementi'],
    ja: ['Telegram で開く', 'TDrive から削除', '{count} 個のファイルをマイドライブに保存', '選択', '{count} 件の項目をダウンロード'],
    ko: ['Telegram에서 열기', 'TDrive에서 제거', '파일 {count}개를 내 드라이브에 저장', '선택', '항목 {count}개 다운로드'],
    nl: ['Openen in Telegram', 'Verwijderen uit TDrive', '{count} bestanden opslaan in Mijn schijf', 'Selecteren', '{count} items downloaden'],
    pl: ['Otwórz w Telegramie', 'Usuń z TDrive', 'Zapisz na moim dysku ({count})', 'Zaznacz', 'Pobierz zaznaczone ({count})'],
    'pt-BR': ['Abrir no Telegram', 'Remover do TDrive', 'Salvar {count} arquivos no Meu Drive', 'Selecionar', 'Baixar {count} itens'],
    'pt-PT': ['Abrir no Telegram', 'Remover do TDrive', 'Guardar {count} ficheiros em A minha unidade', 'Selecionar', 'Transferir {count} itens'],
    ru: ['Открыть в Telegram', 'Удалить из TDrive', 'Сохранить на Мой диск ({count})', 'Выбрать', 'Скачать выбранное ({count})'],
    th: ['เปิดใน Telegram', 'นำออกจาก TDrive', 'บันทึกไฟล์ {count} รายการไปยังไดรฟ์ของฉัน', 'เลือก', 'ดาวน์โหลด {count} รายการ'],
    tr: ['Telegram’da aç', 'TDrive’dan kaldır', '{count} dosyayı Sürücüm’e kaydet', 'Seç', '{count} öğeyi indir'],
    uk: ['Відкрити в Telegram', 'Видалити з TDrive', 'Зберегти на Мій диск ({count})', 'Вибрати', 'Завантажити вибране ({count})'],
    ur: ['Telegram میں کھولیں', 'TDrive سے ہٹائیں', 'منتخب فائلیں ({count}) میری ڈرائیو میں محفوظ کریں', 'منتخب کریں', 'منتخب آئٹمز ({count}) ڈاؤن لوڈ کریں'],
    vi: ['Mở trong Telegram', 'Xóa khỏi TDrive', 'Lưu {count} tệp vào Drive của tôi', 'Chọn', 'Tải xuống {count} mục'],
    'zh-CN': ['在 Telegram 中打开', '从 TDrive 移除', '将 {count} 个文件保存到我的云盘', '选择', '下载 {count} 个项目'],
    'zh-TW': ['在 Telegram 中開啟', '從 TDrive 移除', '將 {count} 個檔案儲存到我的雲端硬碟', '選取', '下載 {count} 個項目'],
} satisfies Record<Locale, SourceMenuCopy>;

const videoCopy = {
    en: ['Exit fullscreen', 'Hide estimated finish time', 'Hide estimated finish time (if you resume now)', 'Ends at {time}', 'End time unavailable', '{current} of {duration}', '{current} of unknown'],
    ar: ['الخروج من ملء الشاشة', 'إخفاء وقت الانتهاء المقدّر', 'إخفاء وقت الانتهاء المقدّر (إذا استأنفت الآن)', 'ينتهي عند {time}', 'وقت الانتهاء غير متاح', '{current} من {duration}', '{current}، المدة غير معروفة'],
    bn: ['পূর্ণস্ক্রিন থেকে বের হন', 'আনুমানিক শেষের সময় লুকান', 'আনুমানিক শেষের সময় লুকান (এখন চালু করলে)', 'শেষ হবে {time}-এ', 'শেষের সময় জানা যায়নি', '{duration}-এর মধ্যে {current}', '{current}, মোট সময় অজানা'],
    de: ['Vollbild verlassen', 'Geschätzte Endzeit ausblenden', 'Geschätzte Endzeit ausblenden (bei sofortiger Fortsetzung)', 'Endet um {time}', 'Endzeit nicht verfügbar', '{current} von {duration}', '{current}, Dauer unbekannt'],
    es: ['Salir de pantalla completa', 'Ocultar la hora estimada de finalización', 'Ocultar la hora estimada de finalización (si reanudas ahora)', 'Termina a las {time}', 'Hora de finalización no disponible', '{current} de {duration}', '{current}, duración desconocida'],
    fa: ['خروج از تمام‌صفحه', 'پنهان کردن زمان تقریبی پایان', 'پنهان کردن زمان تقریبی پایان (اگر اکنون پخش را ادامه دهید)', 'پایان در {time}', 'زمان پایان در دسترس نیست', '{current} از {duration}', '{current}، مدت نامشخص'],
    fr: ['Quitter le plein écran', 'Masquer l’heure de fin estimée', 'Masquer l’heure de fin estimée (en reprenant maintenant)', 'Se termine à {time}', 'Heure de fin indisponible', '{current} sur {duration}', '{current}, durée inconnue'],
    he: ['יציאה ממסך מלא', 'הסתרת שעת הסיום המשוערת', 'הסתרת שעת הסיום המשוערת (אם ממשיכים עכשיו)', 'מסתיים בשעה {time}', 'שעת הסיום אינה זמינה', '{current} מתוך {duration}', '{current}, משך לא ידוע'],
    hi: ['फ़ुल स्क्रीन से बाहर निकलें', 'खत्म होने का अनुमानित समय छिपाएँ', 'खत्म होने का अनुमानित समय छिपाएँ (अगर अभी चलाएँ)', 'खत्म होने का समय {time}', 'खत्म होने का समय उपलब्ध नहीं है', '{duration} में से {current}', '{current}, कुल अवधि अज्ञात है'],
    id: ['Keluar dari layar penuh', 'Sembunyikan perkiraan waktu selesai', 'Sembunyikan perkiraan waktu selesai (jika dilanjutkan sekarang)', 'Selesai pukul {time}', 'Waktu selesai tidak tersedia', '{current} dari {duration}', '{current}, durasi tidak diketahui'],
    it: ['Esci da schermo intero', 'Nascondi l’ora di fine stimata', 'Nascondi l’ora di fine stimata (se riprendi ora)', 'Termina alle {time}', 'Ora di fine non disponibile', '{current} di {duration}', '{current}, durata sconosciuta'],
    ja: ['全画面表示を終了', '終了予定時刻を隠す', '終了予定時刻を隠す（今すぐ再開した場合）', '{time} に終了', '終了時刻を表示できません', '{duration} のうち {current}', '{current}、全体の長さは不明'],
    ko: ['전체 화면 종료', '예상 종료 시간 숨기기', '예상 종료 시간 숨기기 (지금 재생을 재개할 경우)', '{time}에 종료', '종료 시간을 알 수 없음', '{duration} 중 {current}', '{current}, 전체 길이 알 수 없음'],
    nl: ['Volledig scherm verlaten', 'Geschatte eindtijd verbergen', 'Geschatte eindtijd verbergen (als je nu verdergaat)', 'Eindigt om {time}', 'Eindtijd niet beschikbaar', '{current} van {duration}', '{current}, duur onbekend'],
    pl: ['Wyjdź z trybu pełnoekranowego', 'Ukryj przewidywaną godzinę zakończenia', 'Ukryj przewidywaną godzinę zakończenia (po wznowieniu teraz)', 'Koniec o {time}', 'Godzina zakończenia niedostępna', '{current} z {duration}', '{current}, czas trwania nieznany'],
    'pt-BR': ['Sair da tela cheia', 'Ocultar a hora estimada de término', 'Ocultar a hora estimada de término (se você retomar agora)', 'Termina às {time}', 'Hora de término indisponível', '{current} de {duration}', '{current}, duração desconhecida'],
    'pt-PT': ['Sair do ecrã inteiro', 'Ocultar a hora prevista de conclusão', 'Ocultar a hora prevista de conclusão (se retomar agora)', 'Termina às {time}', 'Hora de conclusão indisponível', '{current} de {duration}', '{current}, duração desconhecida'],
    ru: ['Выйти из полноэкранного режима', 'Скрыть примерное время окончания', 'Скрыть примерное время окончания (если продолжить сейчас)', 'Закончится в {time}', 'Время окончания неизвестно', '{current} из {duration}', '{current}, длительность неизвестна'],
    th: ['ออกจากโหมดเต็มจอ', 'ซ่อนเวลาสิ้นสุดโดยประมาณ', 'ซ่อนเวลาสิ้นสุดโดยประมาณ (หากเล่นต่อตอนนี้)', 'สิ้นสุดเวลา {time}', 'ไม่ทราบเวลาสิ้นสุด', '{current} จาก {duration}', '{current} ไม่ทราบระยะเวลาทั้งหมด'],
    tr: ['Tam ekrandan çık', 'Tahmini bitiş saatini gizle', 'Tahmini bitiş saatini gizle (şimdi devam ederseniz)', 'Bitiş saati: {time}', 'Bitiş saati bilinmiyor', '{duration} içinde {current}', '{current}, toplam süre bilinmiyor'],
    uk: ['Вийти з повноекранного режиму', 'Приховати приблизний час завершення', 'Приховати приблизний час завершення (якщо продовжити зараз)', 'Завершиться о {time}', 'Час завершення невідомий', '{current} з {duration}', '{current}, тривалість невідома'],
    ur: ['فل اسکرین سے باہر نکلیں', 'ختم ہونے کا تخمینی وقت چھپائیں', 'ختم ہونے کا تخمینی وقت چھپائیں (اگر ابھی دوبارہ چلائیں)', 'ختم ہونے کا وقت {time}', 'ختم ہونے کا وقت دستیاب نہیں ہے', '{duration} میں سے {current}', '{current}، کل دورانیہ نامعلوم ہے'],
    vi: ['Thoát chế độ toàn màn hình', 'Ẩn giờ kết thúc dự kiến', 'Ẩn giờ kết thúc dự kiến (nếu tiếp tục phát ngay)', 'Kết thúc lúc {time}', 'Không có giờ kết thúc', '{current} trên {duration}', '{current}, không rõ thời lượng'],
    'zh-CN': ['退出全屏', '隐藏预计结束时间', '隐藏预计结束时间（如果现在继续播放）', '预计 {time} 结束', '无法估算结束时间', '已播放 {current}，总时长 {duration}', '已播放 {current}，总时长未知'],
    'zh-TW': ['退出全螢幕', '隱藏預計結束時間', '隱藏預計結束時間（如果現在繼續播放）', '預計 {time} 結束', '無法估算結束時間', '已播放 {current}，總長度 {duration}', '已播放 {current}，總長度未知'],
} satisfies Record<Locale, VideoCopy>;

const menuKeys = {
    open: 0, moveTo: 1, copyFiles: 2, uploadFilesHere: 3, uploadFolderHere: 4, deleteItems: 5,
    copyInvite: 6, copyApproval: 7, leaveDrive: 8, checkNow: 9, removeRequest: 10,
} as const;
const videoKeys = {
    exitFullscreen: 0, hideFinish: 1, hideFinishIfPaused: 2, endsAt: 3, endUnavailable: 4,
    timelineKnown: 5, timelineUnknown: 6,
} as const;
const sourceMenuKeys = {
    openInTelegram: 0, removeSource: 1, saveFiles: 2, select: 3, downloadItems: 4,
} as const;

export function desktopMenuText(key: keyof typeof menuKeys, values?: DesktopValues): string {
    return englishCopy(menuCopy[get(desktopLocale)][menuKeys[key]], values);
}

export function desktopVideoText(key: keyof typeof videoKeys, values?: DesktopValues, locale = get(desktopLocale)): string {
    return englishCopy(videoCopy[locale][videoKeys[key]], values);
}

export function desktopSourceMenuText(key: keyof typeof sourceMenuKeys, values?: DesktopValues): string {
    return englishCopy(sourceMenuCopy[get(desktopLocale)][sourceMenuKeys[key]], values);
}
