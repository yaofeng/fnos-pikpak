export type Lang = 'zh-CN' | 'en'

type Entry = { 'zh-CN': string; en: string }

const messages: Record<string, Entry> = {
  'nav.files': { 'zh-CN': '我的文件', en: 'My Files' },
  'nav.tasks': { 'zh-CN': '离线任务', en: 'Offline Tasks' },
  'nav.transfers': { 'zh-CN': '传输', en: 'Transfers' },
  'nav.trash': { 'zh-CN': '回收站', en: 'Trash' },
  'nav.settings': { 'zh-CN': '设置', en: 'Settings' },
  'nav.search': { 'zh-CN': '全网搜索', en: 'Web search' },
  'nav.favorites': { 'zh-CN': '分享收藏夹', en: 'Share favorites' },
  'nav.videoFavorites': { 'zh-CN': '视频收藏夹', en: 'Video favorites' },
  'nav.debug': { 'zh-CN': '调试', en: 'Debug' },
  'state.unbound': { 'zh-CN': '尚未绑定 PikPak 账号', en: 'PikPak account not linked' },
  'state.reauth': {
    'zh-CN': 'PikPak 授权已失效，请重新绑定账号后继续。',
    en: 'Your PikPak authorization expired. Link the account again to continue.',
  },
  'state.reauth_account': {
    'zh-CN': '账号 {name} 需要重新授权',
    en: 'Account {name} needs to be authorized again',
  },
  'action.bind': { 'zh-CN': '绑定账号', en: 'Link account' },
  'action.rebind': { 'zh-CN': '重新登录', en: 'Sign in again' },
  'error.details': { 'zh-CN': '详情', en: 'Details' },
  'error.dismiss': { 'zh-CN': '关闭', en: 'Dismiss' },
  'msg.title': { 'zh-CN': '消息', en: 'Messages' },
  'msg.empty': { 'zh-CN': '暂无消息', en: 'No messages' },
  'msg.clear': { 'zh-CN': '清空列表', en: 'Clear all' },

  // ---- 账号卡片 / Account section ----
  'account.title': { 'zh-CN': 'PikPak 账号', en: 'PikPak account' },
  'account.bound_count': { 'zh-CN': '已绑定 {n} 个', en: '{n} linked' },
  'account.unbound': { 'zh-CN': '未绑定', en: 'Not linked' },
  'account.empty_hint': {
    'zh-CN': '尚未绑定。绑定后本应用才能访问你的 PikPak 文件。',
    en: 'No account linked yet. Only a linked account lets this app reach your PikPak files.',
  },
  'account.add': { 'zh-CN': '添加账号', en: 'Add account' },
  'account.requesting': { 'zh-CN': '申请中…', en: 'Requesting…' },
  'account.rename': { 'zh-CN': '重命名', en: 'Rename' },
  'account.reauthorize': { 'zh-CN': '重新授权', en: 'Re-authorize' },
  'account.unbind': { 'zh-CN': '解绑', en: 'Unlink' },
  'account.unbind_confirm_title': { 'zh-CN': '确认解绑', en: 'Confirm unlink' },
  'account.unbind_warning': {
    'zh-CN':
      '解绑会删除本机保存的该账号 PikPak 凭据，并清除该账号的传输任务记录（其他账号不受影响，已下载的文件保留）。解绑后需要重新授权才能继续使用。',
    en: 'Unlinking deletes this account\'s PikPak credentials stored on this device and clears its transfer records (other accounts are unaffected; downloaded files are kept). Re-authorize after unlinking to use it again.',
  },
  'account.name_label': { 'zh-CN': '账号名称', en: 'Account name' },
  'account.name_empty': { 'zh-CN': '账号名称不能为空', en: 'Account name cannot be empty' },
  'account.default_label': { 'zh-CN': '默认账号', en: 'Default account' },
  'account.vip_platinum': { 'zh-CN': '白金会员', en: 'Platinum member' },
  'account.vip_gold': { 'zh-CN': '黄金会员', en: 'Gold member' },
  'account.name_too_long': {
    'zh-CN': '账号名称过长，最多 50 个字符',
    en: 'Account name is too long; 50 characters at most',
  },
  'account.switch_label': { 'zh-CN': '切换账号', en: 'Switch account' },
  'account.all_accounts': { 'zh-CN': '全部账号', en: 'All accounts' },
  'status.ok': { 'zh-CN': '正常', en: 'OK' },
  'status.reauth': { 'zh-CN': '需重新授权', en: 'Re-auth required' },

  // ---- 设备码流程 / Device-code flow ----
  'flow.open_link': {
    'zh-CN': '在浏览器中打开下面的链接，输入或确认用户码：',
    en: 'Open the link below in a browser and enter or confirm the user code:',
  },
  'flow.copy_link': { 'zh-CN': '复制链接', en: 'Copy link' },
  'flow.copy_failed': {
    'zh-CN': '复制失败，请手动选中链接复制',
    en: 'Copy failed. Select the link and copy it manually.',
  },
  'flow.waiting': { 'zh-CN': '剩余 {time}，等待授权…', en: '{time} left, waiting for authorization…' },
  'flow.retry': { 'zh-CN': '重试', en: 'Retry' },
  'common.cancel': { 'zh-CN': '取消', en: 'Cancel' },
  'dialog.confirm': { 'zh-CN': '确定', en: 'OK' },

  // ---- 设置页 / Settings page ----
  'settings.privacy_line': {
    'zh-CN': '绑定只属于当前飞牛用户（UID {uid}）。其他飞牛用户看不到你的账号、文件和任务。',
    en: 'Accounts belong to the current fnOS user (UID {uid}) only. Other fnOS users cannot see your accounts, files, or tasks.',
  },
  'settings.title': { 'zh-CN': '参数设置', en: 'Preferences' },
  'settings.dirty': { 'zh-CN': '有未保存的修改', en: 'Unsaved changes' },
  'settings.save': { 'zh-CN': '保存', en: 'Save' },
  'settings.saving': { 'zh-CN': '保存中…', en: 'Saving…' },
  'settings.no_changes': { 'zh-CN': '没有改动', en: 'No changes' },
  'settings.saved': { 'zh-CN': '已保存', en: 'Saved' },
  'settings.concurrency_restart': {
    'zh-CN': '并发数在服务重启后生效',
    en: 'The concurrency change takes effect after the service restarts',
  },
  'settings.conflict': { 'zh-CN': '重名策略', en: 'Conflict policy' },
  'settings.conflict_rename': { 'zh-CN': '重命名（保留两份）', en: 'Rename (keep both)' },
  'settings.conflict_skip': { 'zh-CN': '跳过（保留已有文件）', en: 'Skip (keep existing files)' },
  'settings.conflict_overwrite': { 'zh-CN': '覆盖已有文件', en: 'Overwrite existing files' },
  'settings.current_prefix': { 'zh-CN': '当前：{label}', en: 'Current: {label}' },
  'settings.download_dir': { 'zh-CN': '默认下载目录', en: 'Default download directory' },
  'settings.download_dir_placeholder': {
    'zh-CN': '未设置，下载时会提示先设置',
    en: 'Not set; downloads will prompt for one',
  },
  'settings.pick_dir': { 'zh-CN': '选择目录', en: 'Choose folder' },
  'settings.pick_dir_dialog': { 'zh-CN': '选择默认下载目录', en: 'Choose the default download folder' },
  'settings.ask_dir': { 'zh-CN': '默认下载目录（绝对路径）', en: 'Default download folder (absolute path)' },
  'settings.download_dir_hint': {
    'zh-CN': '「我的文件」里的下载直接保存到该目录；必须是已授权共享文件夹内的目录。留空表示不设置。',
    en: 'Downloads from My Files save directly into this folder; it must sit inside an authorized shared folder. Leave empty to leave it unset.',
  },
  'settings.concurrency': { 'zh-CN': '同时下载数（全局）', en: 'Simultaneous downloads (global)' },
  'settings.concurrency_hint': {
    'zh-CN': '所有用户共享这一上限，修改后需要重启服务才生效。',
    en: 'All users share this limit; it takes effect after the service restarts.',
  },
  'settings.search_key': { 'zh-CN': '全网搜索 API Key（全局）', en: 'Web search API key (global)' },
  'settings.search_key_set': { 'zh-CN': '已设置，输入新值可替换', en: 'Set — enter a new value to replace it' },
  'settings.search_key_unset': { 'zh-CN': '未设置（Serper API Key）', en: 'Not set (Serper API key)' },
  'settings.clear': { 'zh-CN': '清除', en: 'Clear' },
  'settings.search_key_hint_a': {
    'zh-CN':
      '「全网搜索」通过 Serper（Google 结果）搜索 mypikpak.com 站内分享页。Key 只存在本机数据库，读取设置时不会返回，也不会写进日志。可以在 serper.dev 免费申请。搜索结果里的 google.com/goto 跳转链接在列表里直接显示，',
    en: 'Web search uses Serper (Google results) to find shared pages on mypikpak.com. The key is stored only in this device\'s database — never returned when settings are read, and never written to logs. You can apply for one free at serper.dev. google.com/goto redirects in the results are shown as-is in the list, and only ',
  },
  'settings.search_key_hint_strong': { 'zh-CN': '点开时', en: 'when opened' },
  'settings.search_key_hint_b': {
    'zh-CN': '才换回真实地址（优先用搜索服务的 /resolve，不消耗额度），所以搜索本身不会因此变慢。',
    en: ' are they resolved to the real address (preferably via the search service\'s /resolve, which costs no quota), so search itself does not slow down.',
  },
  'settings.search_scope': { 'zh-CN': '全网搜索范围', en: 'Web search scope' },
  'settings.scope_share': { 'zh-CN': '只显示分享页（默认）', en: 'Share pages only (default)' },
  'settings.scope_all': { 'zh-CN': '显示全部结果（分享页带图标）', en: 'Show all results (share pages marked)' },
  'settings.scope_hint': {
    'zh-CN':
      '选「只显示分享页」时，不是分享页的结果直接忽略；选「显示全部结果」时，搜索服务返回的结果都会列出（包括不是 PikPak 站内的页面），分享页后面带分享图标，只有分享页在应用内打开，其它页面交给浏览器。',
    en: 'With "Share pages only", results that are not share pages are ignored; with "Show all results", everything the search service returns is listed (including pages outside PikPak), share pages carry a share icon, and only share pages open inside the app while the rest go to the browser.',
  },
  'settings.play_mode': { 'zh-CN': '播放方式', en: 'Playback' },
  'settings.play_proxy': { 'zh-CN': '代理（推荐，签名地址不外泄）', en: 'Proxy (recommended; signed URLs stay private)' },
  'settings.play_redirect': {
    'zh-CN': '跳转（省带宽，浏览器直连 CDN）',
    en: 'Redirect (saves bandwidth; the browser hits the CDN directly)',
  },
  'settings.player': { 'zh-CN': '播放器', en: 'Player' },
  'settings.player_builtin': { 'zh-CN': '内置播放器（应用内）', en: 'Built-in player (in-app)' },
  'settings.player_iina': { 'zh-CN': 'IINA（仅 macOS，直接使用原始链接）', en: 'IINA (macOS only; uses the raw URL)' },
  'settings.player_hint': {
    'zh-CN': '选 IINA 后，预览和完整播放直接把原始链接交给 IINA，不再每次询问；IINA 只在 macOS 上有效。',
    en: 'With IINA, preview and full playback hand the raw URL to IINA directly without asking each time; IINA only works on macOS.',
  },
  'settings.tile_size': { 'zh-CN': '大图标尺寸', en: 'Tile size' },
  'settings.tile_small': { 'zh-CN': '小（默认）', en: 'Small (default)' },
  'settings.tile_medium': { 'zh-CN': '中（1.5 倍）', en: 'Medium (1.5×)' },
  'settings.tile_large': { 'zh-CN': '大（2 倍）', en: 'Large (2×)' },
  'settings.tile_hint': { 'zh-CN': '作用于所有大图标视图。', en: 'Applies to every tile view.' },
  'settings.language': { 'zh-CN': '界面语言', en: 'Language' },

  // ---- 备份 / Backup ----
  'backup.title': { 'zh-CN': '数据备份与恢复', en: 'Backup & restore' },
  'backup.hint': {
    'zh-CN':
      '备份当前飞牛用户的视频收藏、分享收藏和配置参数，导出为一个 JSON 文件。恢复时收藏按条目合并（已存在的跳过，不覆盖本机内容），配置参数直接覆盖。',
    en: 'Backs up the current fnOS user\'s video favorites, share favorites, and preferences into one JSON file. On restore, favorites merge entry by entry (existing ones are skipped; nothing on this device is overwritten), while preferences are replaced outright.',
  },
  'backup.export': { 'zh-CN': '导出备份', en: 'Export backup' },
  'backup.exporting': { 'zh-CN': '导出中…', en: 'Exporting…' },
  'backup.restore': { 'zh-CN': '选择备份文件', en: 'Choose backup file' },
  'backup.restoring': { 'zh-CN': '恢复中…', en: 'Restoring…' },
  'backup.warning': {
    'zh-CN':
      '备份文件包含收藏（含分享密码）和配置参数，不含账号授权与全网搜索 API Key——恢复后需要重新填写搜索 Key。文件可被复制和传播，请妥善保管。',
    en: 'The backup file contains favorites (including share pass-codes) and preferences — not account authorizations or the web-search API key; the key must be re-entered after a restore. The file can be copied around, so keep it safe.',
  },
  'backup.exported': { 'zh-CN': '已导出 {name}', en: 'Exported {name}' },
  'backup.summary_settings': { 'zh-CN': '设置已覆盖 {n} 项', en: '{n} settings overwritten' },
  'backup.summary_share': {
    'zh-CN': '分享收藏新增 {a}、跳过 {s}',
    en: 'share favorites: {a} added, {s} skipped',
  },
  'backup.summary_video': {
    'zh-CN': '视频收藏新增 {a}、跳过 {s}',
    en: 'video favorites: {a} added, {s} skipped',
  },
  'backup.summary_groups': {
    'zh-CN': '分组新增 {a}、合并 {m}',
    en: 'groups: {a} added, {m} merged',
  },
  'backup.summary_accounts': {
    'zh-CN': '账号新增 {a}、已存在 {s}',
    en: 'accounts: {a} added, {s} already existed',
  },
  'backup.full_checkbox': {
    'zh-CN': '包含登录信息与密钥（完整备份）',
    en: 'Include account logins and keys (full backup)',
  },
  'backup.passphrase': { 'zh-CN': '备份口令（至少 8 位）', en: 'Backup passphrase (at least 8 characters)' },
  'backup.passphrase_confirm': { 'zh-CN': '确认口令', en: 'Confirm passphrase' },
  'backup.passphrase_short': { 'zh-CN': '口令至少 8 位', en: 'The passphrase must be at least 8 characters' },
  'backup.passphrase_mismatch': {
    'zh-CN': '两次输入的口令不一致',
    en: 'The two passphrases do not match',
  },
  'backup.import_passphrase': {
    'zh-CN': '该备份已加密，请输入口令',
    en: 'This backup is encrypted. Enter its passphrase.',
  },
  'backup.unlock': { 'zh-CN': '解密并导入', en: 'Decrypt and restore' },
  'backup.full_warning': {
    'zh-CN': '完整备份含登录凭证与应用密钥，请妥善保管。',
    en: 'A full backup contains account credentials and the app key. Keep it safe.',
  },

  // ---- 分享索引缓存 / Share index cache ----
  'cache.title': { 'zh-CN': '分享索引缓存', en: 'Share index cache' },
  'cache.hint': {
    'zh-CN': '分享目录与文件索引保存在 NAS 的 SQLite 中；可导出 JSON 备份或迁移。',
    en: 'Folder and file index for share favorites lives in SQLite on the NAS. Export it as JSON to back up or move it.',
  },
  'cache.shares': { 'zh-CN': '已索引分享', en: 'Indexed shares' },
  'cache.dirs': { 'zh-CN': '目录', en: 'Folders' },
  'cache.entries': { 'zh-CN': '文件条目', en: 'Entries' },
  'cache.last_indexed': { 'zh-CN': '最近索引', en: 'Last indexed' },
  'cache.never': { 'zh-CN': '尚未索引', en: 'Never' },
  'cache.export': { 'zh-CN': '导出缓存', en: 'Export cache' },
  'cache.import': { 'zh-CN': '导入缓存', en: 'Import cache' },
  'cache.manage': { 'zh-CN': '管理缓存', en: 'Manage cache' },
  'cache.manage_title': { 'zh-CN': '缓存管理', en: 'Cache management' },
  'cache.back': { 'zh-CN': '返回设置', en: 'Back to settings' },
  'cache.manage_hint': {
    'zh-CN': '这里列出已收藏或有缓存的分享。刷新可选择重新抓取整个分享，或只补齐上次没有抓到的目录；清空只删除该分享的索引。',
    en: 'Shares that are favorited or have a cache are listed here. Refresh can re-crawl the whole share or only fill in the folders the last pass missed; clear removes only that share\'s index.',
  },
  'cache.th_title': { 'zh-CN': '分享名称', en: 'Share' },
  'cache.th_updated': { 'zh-CN': '最后更新', en: 'Last updated' },
  'cache.th_status': { 'zh-CN': '状态', en: 'Status' },
  'cache.th_actions': { 'zh-CN': '操作', en: 'Actions' },
  'cache.not_favorited': { 'zh-CN': '未收藏', en: 'Not favorited' },
  'cache.refresh_title': { 'zh-CN': '刷新缓存', en: 'Refresh cache' },
  'cache.refresh_ask_title': { 'zh-CN': '刷新「{name}」的缓存', en: 'Refresh the cache for {name}' },
  'cache.refresh_ask_body': {
    'zh-CN': '未过期的缓存需要一起刷新吗？「只补齐缺失」会保留仍在有效期内的目录索引，只抓取上次没有抓到的部分，适合接着没跑完的抓取继续；「全部刷新」会重新抓取整个分享。',
    en: 'Do the caches that are not expired need refreshing too? "Fill in what is missing" keeps every folder still inside its cache window and fetches only what the last pass never reached, which continues an interrupted crawl; "Refresh everything" re-crawls the whole share.',
  },
  'cache.refresh_missing': { 'zh-CN': '只补齐缺失', en: 'Fill in what is missing' },
  'cache.refresh_all': { 'zh-CN': '全部刷新', en: 'Refresh everything' },
  'cache.resume_started': { 'zh-CN': '正在补齐「{name}」缺失的缓存', en: 'Filling in the missing cache for {name}' },
  'cache.clear_one_title': { 'zh-CN': '清空缓存', en: 'Clear cache' },
  'cache.refresh_started': { 'zh-CN': '已开始刷新「{name}」', en: 'Refreshing {name}' },
  'cache.clear_one_confirm': {
    'zh-CN': '清空「{name}」的缓存？该分享需要重新索引后才能搜索；收藏夹的文件计数会回到待计数状态。',
    en: "Clear the cache for {name}? The share must be indexed again before it can be searched, and its favorite totals reset to pending.",
  },
  'cache.cleared_one': { 'zh-CN': '已清空「{name}」的缓存', en: 'Cleared the cache for {name}' },
  'cache.usage_title': { 'zh-CN': '缓存占用', en: 'Cache usage' },
  'cache.usage_hint': {
    'zh-CN':
      '已占用 {used} / 上限 {limit}（{percent}%）。冷数据 {cold}，分布在 {shares} 个长期未访问的未收藏分享。',
    en: 'Using {used} of a {limit} cap ({percent}%). Cold data: {cold} across {shares} unfavorited, long-unvisited shares.',
  },
  'cache.retention_button': { 'zh-CN': '清理冷数据', en: 'Clean cold data' },
  'cache.retention_running': { 'zh-CN': '清理中…', en: 'Cleaning…' },
  'cache.retention_confirm': {
    'zh-CN':
      '将归档并删除 {shares} 个长期未访问的未收藏分享缓存（约 {cold}），归档文件是可重新导入的 JSON。确定继续？',
    en: 'Archive and delete the cache of {shares} unfavorited shares that have not been visited for a long time (about {cold}); the archive is a re-importable JSON file. Continue?',
  },
  'cache.retention_none': { 'zh-CN': '没有需要清理的冷数据。', en: 'There is no cold data to clean.' },
  'cache.retention_done': {
    'zh-CN': '已清理 {shares} 个分享、{entries} 条记录，释放约 {size}；归档 {files} 个文件。',
    en: 'Cleaned {shares} shares and {entries} entries, freeing about {size}; archived {files} files.',
  },
  'cache.retention_last': {
    'zh-CN': '上次清理：{time}，删除 {shares} 个分享 / {entries} 条记录，释放约 {size}。',
    en: 'Last cleanup: {time}; removed {shares} shares / {entries} entries, freeing about {size}.',
  },
  'cache.retention_last_time': { 'zh-CN': '上次清理：{time}。', en: 'Last cleanup: {time}.' },
  'cache.legacy_title': { 'zh-CN': '旧缓存清理', en: 'Legacy cache cleanup' },
  'cache.legacy_hint': {
    'zh-CN': '拆分前的旧缓存表仍占用约 {size}（{rows} 行）。清理会删除这些旧行并回收磁盘空间。',
    en: 'The pre-split cache tables still occupy about {size} ({rows} rows). Cleaning deletes those rows and reclaims the disk space.',
  },
  'cache.legacy_button': { 'zh-CN': '清理旧缓存', en: 'Clean legacy cache' },
  'cache.legacy_running': { 'zh-CN': '清理中…', en: 'Cleaning…' },
  'cache.legacy_started': {
    'zh-CN': '已开始清理旧缓存，完成后会提示释放的空间。',
    en: 'Legacy cache cleanup started; the freed space is reported when it finishes.',
  },
  'cache.legacy_done': { 'zh-CN': '旧缓存已清理，释放 {size}。', en: 'Legacy cache cleaned, freed {size}.' },
  'cache.legacy_confirm': {
    'zh-CN': '将清空 pikpak.db 中的旧缓存表（约 {size}）并回收空间。清理后 PIKPAK_CACHE_DB=off 回退将没有旧缓存可读，缓存需要重新爬取。确定继续？',
    en: 'This deletes the legacy cache tables in pikpak.db (about {size}) and reclaims the space. Afterward PIKPAK_CACHE_DB=off has no old cache to read and the cache must be crawled again. Continue?',
  },
  'cache.empty': { 'zh-CN': '还没有可管理的分享缓存。', en: 'There is no share cache to manage yet.' },
  'cache.status_indexed': { 'zh-CN': '已索引', en: 'Indexed' },
  'cache.status_truncated': { 'zh-CN': '已截断', en: 'Truncated' },
  'cache.status_partial': { 'zh-CN': '部分索引', en: 'Partially indexed' },
  'cache.retry_at': { 'zh-CN': '将于 {time} 自动重试', en: 'Retrying automatically at {time}' },
  'cache.alert_failed': {
    'zh-CN': '「{name}」索引失败：{error}',
    en: 'Indexing failed for {name}: {error}',
  },
  'cache.alert_retry_at': {
    'zh-CN': '将于 {time} 自动重试；也可在缓存管理中立即刷新',
    en: 'Retrying automatically at {time}; refresh it from cache management to try now',
  },
  'cache.alert_partial': {
    'zh-CN': '「{name}」索引中断，已保存部分结果',
    en: 'Indexing for {name} stopped early; partial results were saved',
  },
  'cache.alert_partial_detail': {
    'zh-CN': '可在 设置 → 缓存管理 中刷新，选择「只补齐缺失」接着抓完',
    en: 'Refresh it in Settings → Cache management and choose "Fill in what is missing" to finish',
  },
  'cache.status_error': { 'zh-CN': '索引失败：{error}', en: 'Index failed: {error}' },
  'cache.exported': { 'zh-CN': '已导出 {name}', en: 'Exported {name}' },
  'cache.imported': {
    'zh-CN': '已导入 {shares} 个分享、{dirs} 个目录、{entries} 个条目',
    en: 'Imported {shares} shares, {dirs} folders, {entries} entries',
  },
  'cache.indexing': {
    'zh-CN': '正在索引：{folders} 个目录，{entries} 个条目',
    en: 'Indexing: {folders} folders, {entries} entries',
  },

  // ---- 共享文件夹 / Shared folders ----
  'folders.title': { 'zh-CN': '已授权的共享文件夹', en: 'Authorized shared folders' },
  'folders.count': { 'zh-CN': '{n} 个', en: '{n}' },
  'folders.empty': {
    'zh-CN': 'fnOS 没有返回可访问的共享文件夹，或当前不是从飞牛网关访问。',
    en: 'fnOS returned no accessible shared folders, or this app is not being reached through the fnOS gateway.',
  },
  'folders.hint': {
    'zh-CN': '下载与上传只允许写这些目录及其子目录。',
    en: 'Downloads and uploads may only write these folders and their subfolders.',
  },

  // ---- 关于 / About ----
  'about.title': { 'zh-CN': '关于', en: 'About' },
  'common.refresh': { 'zh-CN': '刷新', en: 'Refresh' },
  'about.version': { 'zh-CN': '版本', en: 'Version' },
  'about.dev': { 'zh-CN': '开发版', en: 'Development build' },
  'about.db_size': { 'zh-CN': '数据库大小', en: 'Database size' },
  'about.db_business': { 'zh-CN': '业务库', en: 'business' },
  'about.db_cache': { 'zh-CN': '缓存库', en: 'cache' },
  'about.task_records': { 'zh-CN': '任务记录', en: 'Task records' },
  'about.download_short': { 'zh-CN': '下载', en: 'downloads' },
  'about.upload_short': { 'zh-CN': '上传', en: 'uploads' },
  'about.fnos_api': { 'zh-CN': '飞牛 Open API', en: 'fnOS Open API' },
  'about.available': { 'zh-CN': '可用', en: 'Available' },
  'about.unavailable_dev': { 'zh-CN': '不可用（开发模式）', en: 'Unavailable (development mode)' },
  'about.recent_errors': { 'zh-CN': '最近错误', en: 'Recent errors' },
  'about.no_failures': { 'zh-CN': '没有失败记录。', en: 'No failure records.' },
  'about.th_kind': { 'zh-CN': '类型', en: 'Kind' },
  'about.th_id': { 'zh-CN': '编号', en: 'ID' },
  'about.th_code': { 'zh-CN': '错误码', en: 'Code' },
  'about.th_desc': { 'zh-CN': '说明', en: 'Detail' },
  'about.kind_upload': { 'zh-CN': '上传', en: 'Upload' },
  'about.kind_download': { 'zh-CN': '下载', en: 'Download' },

  // ---- 传输/任务通用 / Transfers & offline tasks ----
  'time.seconds': { 'zh-CN': '{n} 秒', en: '{n}s' },
  'time.min_sec': { 'zh-CN': '{m} 分 {ss} 秒', en: '{m}m {ss}s' },
  'time.hour_min': { 'zh-CN': '{h} 时 {mm} 分', en: '{h}h {mm}m' },
  'status.queued': { 'zh-CN': '排队中', en: 'Queued' },
  'transfer.running': { 'zh-CN': '传输中', en: 'Transferring' },
  'task.running': { 'zh-CN': '下载中', en: 'Downloading' },
  'transfer.paused': { 'zh-CN': '已暂停', en: 'Paused' },
  'status.done': { 'zh-CN': '已完成', en: 'Done' },
  'status.canceled': { 'zh-CN': '已取消', en: 'Canceled' },
  'transfer.skipped': { 'zh-CN': '已跳过（同名）', en: 'Skipped (same name)' },
  'status.failed': { 'zh-CN': '失败：{reason}', en: 'Failed: {reason}' },
  'status.failed_plain': { 'zh-CN': '失败', en: 'Failed' },

  // ---- 下载队列 / Download queue ----
  'download.queued': {
    'zh-CN': '已加入下载队列：{n} 个{skipped}。可在「传输」中查看进度。',
    en: 'Queued {n} downloads{skipped}. Track them under Transfers.',
  },
  'download.queued_skipped': {
    'zh-CN': '，跳过 {n} 个同名文件',
    en: ', {n} same-name file(s) skipped',
  },
  'download.mark_downloaded': { 'zh-CN': '标记为已下载', en: 'Mark as downloaded' },
  'download.mark_not_downloaded': { 'zh-CN': '标记为未下载', en: 'Mark as not downloaded' },
  'download.marked_downloaded': { 'zh-CN': '已标记为已下载', en: 'Marked as downloaded' },
  'download.marked_not_downloaded': { 'zh-CN': '已标记为未下载', en: 'Marked as not downloaded' },
  'download.dir_unset': {
    'zh-CN': '还没有设置默认下载目录，请到「设置 → 传输」指定一个目录。',
    en: 'No default download folder is set. Pick one under Settings → Transfers.',
  },

  // ---- 删除 / Delete notices ----
  'files.notice_trashed': { 'zh-CN': '已移入回收站', en: 'Moved to trash' },
  'files.notice_deleted': { 'zh-CN': '已永久删除', en: 'Permanently deleted' },

  // ---- 视频准备 / Video preparation ----
  'video.prepare_failed': { 'zh-CN': '视频准备失败', en: 'Video preparation failed' },
  'video.prepare_timeout': {
    'zh-CN': '视频准备超时，请稍后重试',
    en: 'Video preparation timed out. Try again later.',
  },

  // ---- 分享收藏 / Share favorites ----
  'shares.stats_unavailable': { 'zh-CN': '无法统计这个分享', en: 'This share could not be counted' },
  'shares.stats_pending': { 'zh-CN': '进入分享后自动统计', en: 'Counted automatically after you open the share' },
  'videoFavorites.unknown_share': { 'zh-CN': '未知分享', en: 'Unknown share' },
  'settings.ask_path_invalid': {
    'zh-CN': '请填写绝对路径（以 / 开头）',
    en: 'Enter an absolute path (starting with /)',
  },

  // ---- 通用 / Common ----
  'common.loading': { 'zh-CN': '加载中…', en: 'Loading…' },
  'common.download': { 'zh-CN': '下载', en: 'Download' },
  'common.close': { 'zh-CN': '关闭', en: 'Close' },
  'common.collapse': { 'zh-CN': '收起', en: 'Collapse' },
  'app.transfer_title': { 'zh-CN': '共 {n} 个传输任务', en: '{n} active transfers' },
  'app.transfer_line': { 'zh-CN': '{n} 个任务', en: '{n} tasks' },
  'app.capacity': { 'zh-CN': '总容量', en: 'Capacity' },

  // ---- 文件列表 / File list ----
  'files.th_name': { 'zh-CN': '文件名', en: 'Name' },
  'files.th_size': { 'zh-CN': '大小', en: 'Size' },
  'files.th_modified': { 'zh-CN': '修改时间', en: 'Modified' },
  'files.th_path': { 'zh-CN': '位置', en: 'Path' },
  'files.th_share': { 'zh-CN': '分享', en: 'Share' },
  'hover.account': { 'zh-CN': '账号', en: 'Account' },
  'files.open': { 'zh-CN': '打开', en: 'Open' },
  'files.account_errors': {
    'zh-CN': '部分账号的文件没有加载：',
    en: "Some accounts' files did not load:",
  },
  'statusbar.total': { 'zh-CN': '共 {n} 项', en: '{n} items' },
  'statusbar.selected_of': { 'zh-CN': '选中 {n} 项（共 {total} 项）', en: '{n} of {total} selected' },

  // ---- 播放器 / Player ----
  'player.fullscreen': { 'zh-CN': '全屏', en: 'Fullscreen' },
  'player.loading': { 'zh-CN': '正在获取播放地址…', en: 'Fetching the stream URL…' },
  'player.unsupported': {
    'zh-CN': '浏览器不支持该编码（{mime}），可下载后使用本地播放器观看。',
    en: 'The browser cannot decode this format ({mime}). Download it and watch in a local player.',
  },

  // ---- 图片浮窗 / Image viewer ----
  'imageviewer.download': { 'zh-CN': '下载', en: 'Download' },
  'imageviewer.close': { 'zh-CN': '关闭', en: 'Close' },
  'imageviewer.prev': { 'zh-CN': '上一张', en: 'Previous image' },
  'imageviewer.next': { 'zh-CN': '下一张', en: 'Next image' },
  'imageviewer.failed': { 'zh-CN': '图片加载失败。', en: 'The image could not be loaded.' },
  'common.empty': { 'zh-CN': '暂无记录。', en: 'Nothing here yet.' },
  'common.delete': { 'zh-CN': '删除', en: 'Delete' },
  'common.upload': { 'zh-CN': '上传', en: 'Upload' },
  'common.submitted': {
    'zh-CN': '任务已提交，稍后自动刷新',
    en: 'Submitted — the list refreshes on its own',
  },
  'common.account_error_line': { 'zh-CN': '账号 {name}：{error}', en: 'account {name}: {error}' },

  // ---- 回收站 / Trash ----
  'trash.title': { 'zh-CN': '回收站', en: 'Trash' },
  'trash.confirm_delete': {
    'zh-CN': '永久删除 {n} 项？此操作不可恢复。',
    en: 'Permanently delete {n} items? This cannot be undone.',
  },
  'trash.restore': { 'zh-CN': '恢复', en: 'Restore' },
  'trash.delete_forever': { 'zh-CN': '永久删除', en: 'Delete forever' },
  'trash.empty': { 'zh-CN': '清空回收站', en: 'Empty trash' },
  'trash.empty_state': { 'zh-CN': '回收站是空的。', en: 'The trash is empty.' },
  'trash.restored': { 'zh-CN': '已恢复', en: 'Restored' },
  'trash.confirm_empty_prompt': {
    'zh-CN': '清空回收站会永久删除全部文件，且不可恢复。输入"确认"继续：',
    en: 'Emptying the trash permanently deletes every file and cannot be undone. Type "CONFIRM" to continue:',
  },
  'trash.confirm_word': { 'zh-CN': '确认', en: 'CONFIRM' },
  'trash.empty_submitted': { 'zh-CN': '清空任务已提交', en: 'Emptying submitted' },
  'trash.emptied': { 'zh-CN': '回收站已清空', en: 'The trash is empty now.' },

  // ---- 离线任务 / Offline tasks ----
  'tasks.title': { 'zh-CN': '离线任务', en: 'Offline Tasks' },
  'tasks.created_via': {
    'zh-CN': '已通过账号 {name} 创建离线任务',
    en: 'Offline task created via account {name}',
  },
  'tasks.retry_submitted': { 'zh-CN': '已提交重试', en: 'Retry submitted' },
  'tasks.confirm_delete': {
    'zh-CN': '删除任务「{name}」{extra}？',
    en: 'Delete task "{name}"{extra}?',
  },
  'tasks.confirm_delete_extra': {
    'zh-CN': '，并删除已下载的文件',
    en: ' and its downloaded files',
  },
  'tasks.confirm_clear': {
    'zh-CN': '清理所有已结束的任务记录？已下载的文件会保留。',
    en: 'Clear every finished task record? Downloaded files are kept.',
  },
  'tasks.cleared': { 'zh-CN': '已清理 {n} 个已结束任务', en: 'Cleared {n} finished tasks' },
  'tasks.nothing_to_clear': {
    'zh-CN': '没有需要清理的已结束任务',
    en: 'No finished tasks to clear',
  },
  'tasks.active_count': { 'zh-CN': '{n} 个进行中', en: '{n} in progress' },
  'tasks.clear_finished': { 'zh-CN': '清理已结束', en: 'Clear finished' },
  'tasks.link_placeholder': {
    'zh-CN': '粘贴磁力链接或下载链接',
    en: 'Paste a magnet or download link',
  },
  'tasks.create': { 'zh-CN': '新建任务', en: 'New task' },
  'tasks.delete_files_flag': {
    'zh-CN': '删除任务时同时删除已下载的文件',
    en: 'Also delete downloaded files when removing a task',
  },
  'tasks.account_errors': {
    'zh-CN': '部分账号的任务没有加载：',
    en: "Some accounts' tasks did not load:",
  },
  'tasks.empty': {
    'zh-CN': '还没有离线任务。粘贴链接即可创建。',
    en: 'No offline tasks yet. Paste a link to create one.',
  },
  'tasks.type_offline': { 'zh-CN': '离线下载', en: 'Offline download' },
  'tasks.retry': { 'zh-CN': '重试', en: 'Retry' },
  'tasks.hint': {
    'zh-CN': '任务列表来自 PikPak，页面可见时每 3 秒刷新一次。',
    en: 'Tasks come from PikPak; the list refreshes every 3 s while this page is visible.',
  },

  // ---- 传输 / Transfers ----
  'transfers.confirm_delete_file': {
    'zh-CN': '同时删除已下载的文件「{name}」？\n取消则只移除任务记录。',
    en: 'Also delete the downloaded file "{name}"?\nCancel to remove just the task record.',
  },
  'transfers.hint_downloads': {
    'zh-CN': '在「我的文件」里选中文件后点「下载」创建任务。',
    en: 'Select files in My Files and click Download to create tasks.',
  },
  'transfers.hint_uploads': {
    'zh-CN': '在「我的文件」里点「上传」把飞牛上的文件传到 PikPak。',
    en: 'Click Upload in My Files to send files from this fnOS box to PikPak.',
  },
  'transfers.empty_downloads': { 'zh-CN': '还没有下载任务。', en: 'No download tasks yet.' },
  'transfers.empty_uploads': { 'zh-CN': '还没有上传任务。', en: 'No upload tasks yet.' },
  'transfers.eta_prefix': { 'zh-CN': '剩余', en: 'ETA' },
  'transfers.pause': { 'zh-CN': '暂停', en: 'Pause' },
  'transfers.resume': { 'zh-CN': '继续', en: 'Resume' },
  'transfers.open_folder': { 'zh-CN': '打开所在目录', en: 'Show in folder' },
  'transfers.remove_record': { 'zh-CN': '移除记录', en: 'Remove record' },

  // ---- 全网搜索 / Web search ----
  'search.added_favorite': { 'zh-CN': '已加入收藏夹', en: 'Added to favorites' },
  'search.copy_failed': {
    'zh-CN': '复制地址失败，请打开标签页后手动复制',
    en: 'Copy failed. Open the tab and copy the address manually.',
  },
  'search.tabs_label': { 'zh-CN': '搜索结果标签页', en: 'Search result tabs' },
  'search.enter_preview': { 'zh-CN': '进入预览', en: 'Enter preview' },
  'search.back_to_results': { 'zh-CN': '返回搜索结果', en: 'Back to results' },
  'search.close_tab': { 'zh-CN': '关闭标签页', en: 'Close tab' },
  'search.address_copied': { 'zh-CN': '已复制地址', en: 'Address copied' },
  'search.logo': { 'zh-CN': '搜索', en: 'Search' },
  'search.placeholder': {
    'zh-CN': '搜索 mypikpak.com 上的分享内容',
    en: 'Search shares on mypikpak.com',
  },
  'search.keyword_label': { 'zh-CN': '搜索关键词', en: 'Search keyword' },
  'search.searching': { 'zh-CN': '搜索中…', en: 'Searching…' },
  'search.search': { 'zh-CN': '搜索', en: 'Search' },
  'search.need_key_a': { 'zh-CN': '全网搜索需要先在', en: 'To use web search, fill in the search API key in' },
  'search.need_key_b': { 'zh-CN': '里填写搜索 API Key。', en: 'first.' },
  'search.loaded_count': { 'zh-CN': '已加载 {n} 条结果', en: '{n} results loaded' },
  'search.dropped_hint': {
    'zh-CN':
      '搜索引擎返回 {raw} 条原始结果，其中 {kept} 条是 PikPak 分享页或待解析的分享链接，其余不是分享页，已忽略。',
    en: 'The engine returned {raw} raw results; {kept} are PikPak share pages or links still to resolve. The rest are not share pages and were ignored.',
  },
  'search.all_hint': {
    'zh-CN':
      '搜索引擎返回 {raw} 条结果，其中 {shares} 条是 PikPak 分享页（带分享图标）；其余不是分享页，在浏览器中打开。',
    en: 'The engine returned {raw} results; {shares} are PikPak share pages (marked with an icon). The rest open in the browser.',
  },
  'search.no_results': {
    'zh-CN': '没有找到「{query}」相关的分享页。搜索引擎只收录公开分享，未分享的文件和文件夹搜不到。',
    en: 'No share pages match "{query}". The engine only indexes public shares; unshared files and folders cannot be found.',
  },
  'search.share_badge': { 'zh-CN': 'PikPak 分享页', en: 'PikPak share page' },
  'search.loading_more': { 'zh-CN': '正在加载更多…', en: 'Loading more…' },
  'search.no_more': { 'zh-CN': '没有更多结果了', en: 'No more results' },
  'search.copy_address': { 'zh-CN': '复制地址', en: 'Copy address' },
  'search.add_favorite': { 'zh-CN': '加入收藏', en: 'Add to favorites' },

  // ---- 分享收藏夹 / Share favorites ----
  'favorites.title': { 'zh-CN': '分享收藏夹', en: 'Share Favorites' },
  'favorites.added': { 'zh-CN': '已加入分享收藏夹', en: 'Added to share favorites' },
  'favorites.rename_prompt': {
    'zh-CN': '新名称（留空恢复原名）',
    en: 'New name (leave empty to restore the original)',
  },
  'favorites.renamed': { 'zh-CN': '已重命名（仅本机显示）', en: 'Renamed (this device only)' },
  'favorites.name_restored': { 'zh-CN': '已恢复原名', en: 'Original name restored' },
  'favorites.one_label': { 'zh-CN': '「{name}」', en: '"{name}"' },
  'favorites.count_label': { 'zh-CN': '{n} 个分享', en: '{n} shares' },
  'favorites.confirm_remove': {
    'zh-CN': '从分享收藏夹移除{label}？分享本身不会受影响。',
    en: 'Remove {label} from share favorites? The share itself is unaffected.',
  },
  'favorites.removed': { 'zh-CN': '已移除{label}', en: 'Removed {label}' },
  'favorites.filter_placeholder': {
    'zh-CN': '筛选分享名称或创建者',
    en: 'Filter by name or owner',
  },
  'favorites.search_placeholder': {
    'zh-CN': '搜索收藏分享内的文件（& 同时包含，| 任一包含）',
    en: 'Search files in favorite shares (& all terms, | any term)',
  },
  'favorites.search_empty': {
    'zh-CN': '没有匹配的文件或文件夹。',
    en: 'No matching files or folders.',
  },
  'favorites.search_failed': {
    'zh-CN': '搜索失败，请稍后重试。',
    en: 'Search failed. Try again in a moment.',
  },
  'favorites.search_indexing': {
    'zh-CN': '正在为搜索建立索引…（已扫描 {folders} 个文件夹、{entries} 个条目）',
    en: 'Building the search index… ({folders} folders, {entries} entries scanned)',
  },
  'favorites.search_incomplete': {
    'zh-CN': '部分分享尚未建立索引，搜索结果可能不完整。',
    en: 'Some shares are not indexed yet, so results may be incomplete.',
  },
  'favorites.search_truncated': {
    'zh-CN': '显示前 {shown} 条，共 {total} 条。',
    en: 'Showing first {shown} of {total}.',
  },
  'favorites.search_truncated_at_least': {
    'zh-CN': '显示前 {shown} 条，至少共 {total} 条。',
    en: 'Showing first {shown} of at least {total}.',
  },
  'favorites.add': { 'zh-CN': '新增收藏', en: 'Add share' },
  'favorites.go_search': { 'zh-CN': '去全网搜索', en: 'Find shares' },
  'favorites.open_location': { 'zh-CN': '打开所在位置', en: 'Open location' },
  'favorites.sort_label': { 'zh-CN': '排序', en: 'Sort' },
  'favorites.sort_default': { 'zh-CN': '默认（收藏时间）', en: 'Default (time saved)' },
  'favorites.col_name': { 'zh-CN': '分享名称', en: 'Name' },
  'favorites.col_owner': { 'zh-CN': '创建者', en: 'Owner' },
  'favorites.col_count': { 'zh-CN': '总文件数', en: 'Files' },
  'favorites.col_size': { 'zh-CN': '总大小', en: 'Size' },
  'favorites.col_shared': { 'zh-CN': '分享时间', en: 'Shared' },
  'favorites.col_expire': { 'zh-CN': '过期时间', en: 'Expires' },
  'favorites.url_placeholder': {
    'zh-CN': '粘贴分享链接，例如 https://mypikpak.com/s/xxxx?pwd=1234',
    en: 'Paste a share link, e.g. https://mypikpak.com/s/xxxx?pwd=1234',
  },
  'favorites.url_label': { 'zh-CN': '分享链接', en: 'Share link' },
  'favorites.empty': { 'zh-CN': '分享收藏夹还是空的。', en: 'Share favorites is empty.' },
  'favorites.empty_hint': {
    'zh-CN': '点「新增收藏」粘贴分享链接，或者在全网搜索里右键标签页选「收藏分享」，之后可以在这里直接进入。',
    en: 'Click "Add share" to paste a link, or right-click a tab under web search and choose "Add to favorites"; saved shares open here directly.',
  },
  'favorites.no_match': { 'zh-CN': '没有匹配的分享。', en: 'No matching shares.' },
  'favorites.protected': { 'zh-CN': '有密码', en: 'Password' },
  'favorites.forever': { 'zh-CN': '永久', en: 'Never expires' },

  // ---- 视频收藏夹 / Video favorites ----
  'vfav.iina_hint': {
    'zh-CN': '已交给 IINA 打开；若没有打开，可能尚未安装 IINA（可在设置里改回内置播放器）',
    en: 'Handed to IINA. If nothing opened, IINA may not be installed (switch back to the built-in player in Settings).',
  },
  'vfav.opening_restored': {
    'zh-CN': '正在打开 Pack From Shared 中已转存的视频…',
    en: 'Opening the copy already in Pack From Shared…',
  },
  'vfav.restoring': {
    'zh-CN': '正在把视频转存到「Pack From Shared」…',
    en: 'Restoring the video into Pack From Shared…',
  },
  'vfav.prepare_no_stream': {
    'zh-CN': '视频准备失败，请稍后重试',
    en: 'Preparation finished without a stream. Try again later.',
  },
  'vfav.restoring_for_download': {
    'zh-CN': '正在转存 {n} 个视频以便下载…',
    en: 'Restoring {n} videos for download…',
  },
  'videoFavorites.ungrouped': { 'zh-CN': '未分组', en: 'Ungrouped' },
  'vfav.group_rename_prompt': {
    'zh-CN': '分组名称（仅本机显示）',
    en: 'Group name (this device only)',
  },
  'vfav.rename_group': { 'zh-CN': '重命名分组', en: 'Rename group' },
  'vfav.rename_group_title': {
    'zh-CN': '把选中视频的分组统一改成输入的名称；留空表示未分组',
    en: 'Move the selected videos into one group; leave blank for Ungrouped',
  },
  'vfav.rename_group_prompt': {
    'zh-CN': '新的分组名称（留空表示未分组）',
    en: 'New group name (leave blank for Ungrouped)',
  },
  'vfav.reserved_group_name': {
    'zh-CN': '这个名称是系统保留名称，请换一个',
    en: 'That name is reserved; choose another one',
  },
  'vfav.group_renamed': { 'zh-CN': '分组已改为「{label}」', en: 'Group renamed to "{label}"' },
  'vfav.drag_group_title': { 'zh-CN': '拖到分组卡片上松开', en: 'Drop on a group card' },
  'vfav.moved_count': {
    'zh-CN': '已把 {n} 个视频移到「{target}」',
    en: 'Moved {n} video(s) to "{target}"',
  },
  'vfav.moved_to': {
    'zh-CN': '「{name}」已移到「{target}」',
    en: '"{name}" moved to "{target}"',
  },
  'vfav.count_label': { 'zh-CN': '{n} 个视频', en: '{n} videos' },
  'vfav.confirm_remove': {
    'zh-CN': '从视频收藏夹移除{label}？分享本身不会受影响。',
    en: 'Remove {label} from video favorites? The share itself is unaffected.',
  },
  'vfav.preview': { 'zh-CN': '预览', en: 'Preview' },
  'vfav.fullplay_title': {
    'zh-CN': '转存到「Pack From Shared」后播放，空间不足时自动清理最早的视频',
    en: 'Plays a copy restored into Pack From Shared; the oldest videos are purged when space runs short',
  },
  'vfav.preparing': { 'zh-CN': '准备中…', en: 'Preparing…' },
  'vfav.fullplay': { 'zh-CN': '完整播放', en: 'Full playback' },
  'vfav.download_title': {
    'zh-CN': '先转存到「Pack From Shared」，再加入下载队列',
    en: 'Restore into Pack From Shared first, then queue the download',
  },
  'vfav.preparing_download': { 'zh-CN': '准备下载…', en: 'Preparing download…' },
  'vfav.remove_favorite': { 'zh-CN': '移除收藏', en: 'Remove favorite' },
  'vfav.view_label': { 'zh-CN': '视图', en: 'View' },
  'vfav.view_list': { 'zh-CN': '列表视图', en: 'List view' },
  'vfav.view_grid': { 'zh-CN': '大图标视图', en: 'Tile view' },
  'vfav.empty': { 'zh-CN': '视频收藏夹还是空的。', en: 'Video favorites is empty.' },
  'vfav.empty_hint': {
    'zh-CN': '在分享里选中视频后点「收藏视频」，之后可以在这里直接预览或完整播放。',
    en: 'Select videos in a share and click "Favorite videos"; they open here for preview or full playback.',
  },
  'vfav.group_count': { 'zh-CN': '{n} 个视频', en: '{n} videos' },
  'vfav.group_rename_title': {
    'zh-CN': '重命名这个分组（仅本机显示）',
    en: 'Rename this group (this device only)',
  },
  'vfav.restored_badge': {
    'zh-CN': '已转存到 Pack From Shared',
    en: 'Restored into Pack From Shared',
  },
  'vfav.col_favorited': { 'zh-CN': '收藏时间', en: 'Saved' },

  // ---- 分享浏览 / Share browser ----
  'share.badge_star': { 'zh-CN': '已在视频收藏夹', en: 'In video favorites' },
  'share.badge_downloaded': { 'zh-CN': '已下载', en: 'Downloaded' },
  'share.fallback_title': { 'zh-CN': '分享', en: 'Share' },
  'share.restored_one': {
    'zh-CN': '「{name}」已转存到账号 {account}',
    en: '"{name}" restored into account {account}',
  },
  'share.restored_many': {
    'zh-CN': '{n} 项已转存到账号 {account}',
    en: '{n} items restored into account {account}',
  },
  'share.unfavorited': { 'zh-CN': '已取消收藏', en: 'Removed from favorites' },
  'share.favorited': { 'zh-CN': '已收藏这个分享', en: 'Share favorited' },
  'share.vfav_one': {
    'zh-CN': '「{name}」已加入视频收藏夹',
    en: '"{name}" added to video favorites',
  },
  'share.vfav_many': {
    'zh-CN': '{n} 个视频已加入视频收藏夹',
    en: '{n} videos added to video favorites',
  },
  'share.need_pass': { 'zh-CN': '该分享需要访问密码', en: 'This share needs a pass code' },
  'share.pass_placeholder': { 'zh-CN': '访问密码', en: 'Pass code' },
  'share.opening': { 'zh-CN': '打开中…', en: 'Opening…' },
  'share.open': { 'zh-CN': '打开', en: 'Open' },
  'share.home_title': { 'zh-CN': '收藏夹主页', en: 'Favorites home' },
  'share.up_title': { 'zh-CN': '上一级', en: 'Up one level' },
  'share.crumbs_label': { 'zh-CN': '分享目录', en: 'Share path' },
  'share.root_title': { 'zh-CN': '分享根目录', en: 'Share root' },
  'share.unfavorite_title': {
    'zh-CN': '取消收藏这个分享',
    en: 'Remove this share from favorites',
  },
  'share.favorite_title': { 'zh-CN': '收藏这个分享', en: 'Favorite this share' },
  'share.filter_placeholder': { 'zh-CN': '在当前目录中筛选', en: 'Filter in this folder' },
  'share.restore': { 'zh-CN': '转存', en: 'Restore' },
  'share.favorite_videos': { 'zh-CN': '收藏视频', en: 'Favorite videos' },
  'share.preview_image_only': {
    'zh-CN': '仅视频和图片可预览',
    en: 'Only videos and images can be previewed',
  },
  'share.fullplay_video_only': {
    'zh-CN': '仅视频可完整播放',
    en: 'Only videos can be fully played',
  },
  'share.search_failed': {
    'zh-CN': '搜索失败，请稍后重试。',
    en: 'Search failed. Try again in a moment.',
  },
  'share.search_empty_local': {
    'zh-CN': '本层无匹配；以下为子目录中的结果。',
    en: 'No matches in this folder; showing results from subfolders.',
  },
  'share.search_empty_subtree': {
    'zh-CN': '本层及子目录都没有匹配的条目。',
    en: 'No matches in this folder or its subfolders.',
  },
  'share.search_truncated': {
    'zh-CN': '显示前 {shown} 条，共 {total} 条。',
    en: 'Showing first {shown} of {total}.',
  },
  'share.search_truncated_at_least': {
    'zh-CN': '显示前 {shown} 条，至少共 {total} 条。',
    en: 'Showing first {shown} of at least {total}.',
  },
  'share.search_indexing': {
    'zh-CN': '索引更新中，结果可能不完整。',
    en: 'Indexing is still running, so results may be incomplete.',
  },
  'share.cache_stale': {
    'zh-CN': '数据可能不是最新，正在显示上次缓存。',
    en: 'This data may be out of date; showing the last cached copy.',
  },
  'share.cache_removed': {
    'zh-CN': '上游已移除或暂时无法访问，正在显示上次缓存。',
    en: 'The source is no longer available; showing the last cached copy.',
  },
  'share.cache_auth': {
    'zh-CN': '账号认证失效，自动刷新已暂停；请检查账号后重试。',
    en: 'Account authorization failed, so automatic refresh is paused. Check the account and try again.',
  },
  'share.cache_failed': {
    'zh-CN': '上次刷新失败，正在显示上次缓存。',
    en: 'The last refresh failed; showing the previous cached copy.',
  },
  'share.cache_updated': {
    'zh-CN': '上次更新于 {time}',
    en: 'Last updated {time}',
  },
  'share.cache_refreshing': {
    'zh-CN': '正在后台更新…',
    en: 'Refreshing in the background…',
  },
  'share.dir_truncated': {
    'zh-CN': '该目录尚未完整索引，后台会继续补全；稍后刷新即可看到全部条目。',
    en: 'This folder is still being indexed in the background; refresh shortly to see every entry.',
  },
  'share.indexing_empty': {
    'zh-CN': '目录正在建立索引，稍后刷新即可看到内容。',
    en: 'This folder is still being indexed; refresh shortly to see its contents.',
  },
  'share.loaded_count': { 'zh-CN': '已加载 {shown} / {total}', en: '{shown} of {total} loaded' },
  'share.load_more': { 'zh-CN': '加载更多', en: 'Load more' },
  'share.loading_more': { 'zh-CN': '正在加载更多…', en: 'Loading more…' },
  'share.sort_name': { 'zh-CN': '名称', en: 'Name' },
  'share.sort_time': { 'zh-CN': '时间', en: 'Time' },
  'share.empty': { 'zh-CN': '这个分享是空的。', en: 'This share is empty.' },

  // ---- 我的文件 / Files ----
  'files.folder_name_prompt': { 'zh-CN': '文件夹名称', en: 'Folder name' },
  'files.rename_prompt': { 'zh-CN': '新名称', en: 'New name' },
  'files.moved': { 'zh-CN': '已移动', en: 'Moved' },
  'files.copied': { 'zh-CN': '已复制', en: 'Copied' },
  'files.folder_download_unsupported': {
    'zh-CN': '文件夹暂不支持下载，请逐个选择其中的文件。',
    en: 'Folders cannot be downloaded; select the files inside them one by one.',
  },
  'files.pick_upload_files': { 'zh-CN': '选择要上传的文件', en: 'Choose files to upload' },
  'files.ask_upload_file': {
    'zh-CN': '要上传的文件（绝对路径）',
    en: 'File to upload (absolute path)',
  },
  'files.queued_uploads': {
    'zh-CN': '已加入上传队列：{n} 个。可在「传输」中查看进度。',
    en: 'Queued {n} uploads. Track them under Transfers.',
  },
  'files.move_into_self': {
    'zh-CN': '不能把文件夹移动到它自己里面',
    en: 'A folder cannot be moved into itself',
  },
  'files.upload': { 'zh-CN': '上传', en: 'Upload' },
  'files.new_folder': { 'zh-CN': '新建文件夹', en: 'New folder' },
  'files.merged_readonly': {
    'zh-CN': '合并视图下不可用，请选择具体账号',
    en: 'Not available in the all-accounts view. Pick a single account.',
  },
  'files.more': { 'zh-CN': '更多', en: 'More' },
  'files.filter_label': { 'zh-CN': '筛选', en: 'Filter' },
  'files.kind_all': { 'zh-CN': '全部', en: 'All' },
  'files.kind_folder': { 'zh-CN': '文件夹', en: 'Folders' },
  'files.kind_file': { 'zh-CN': '文件', en: 'Files' },
  'files.empty_folder': { 'zh-CN': '这个文件夹是空的。', en: 'This folder is empty.' },
  'files.no_match': { 'zh-CN': '没有匹配的条目。', en: 'No matching entries.' },
  'files.move_to': { 'zh-CN': '移动到…', en: 'Move to…' },
  'files.copy_to': { 'zh-CN': '复制到…', en: 'Copy to…' },
  'files.play': { 'zh-CN': '播放', en: 'Play' },
  'files.preview': { 'zh-CN': '预览', en: 'Preview' },
  'files.trash_it': { 'zh-CN': '移入回收站', en: 'Move to trash' },
  'files.select_all': { 'zh-CN': '全选', en: 'Select all' },
  'files.clear_selection': { 'zh-CN': '取消选择', en: 'Clear selection' },
  'files.root_dest': { 'zh-CN': '我的文件（根目录）', en: 'My Files (root)' },
  'files.move_hint': {
    'zh-CN': '已选 {n} 项。也可以把它们拖到面包屑上的文件夹。',
    en: '{n} selected. You can also drag them onto a folder in the breadcrumb.',
  },
  'files.remove_ask': { 'zh-CN': '删除 {n} 项？', en: 'Delete {n} items?' },
  'files.remove_hint': {
    'zh-CN': '移入回收站后仍可找回；永久删除会跳过回收站，无法恢复。',
    en: 'Trashed items can still be restored; permanent deletion skips the trash and cannot be undone.',
  },

  // ---- 缓存 / Cache ----
  'cache.refresh_failed': {
    'zh-CN': '后台刷新失败，仍显示缓存内容',
    en: 'Background refresh failed; showing cached content',
  },

  // ---- 调试 / Debug ----
  'debug.title': { 'zh-CN': 'PikPak 调试', en: 'PikPak Debug' },
  'debug.m0': { 'zh-CN': 'M0 验证版', en: 'M0 verification build' },
  'debug.health': { 'zh-CN': '服务状态', en: 'Service health' },
  'debug.checking': { 'zh-CN': '检查中…', en: 'Checking…' },
  'debug.dt_uid': { 'zh-CN': '飞牛用户 UID', en: 'fnOS user UID' },
  'debug.gateway': { 'zh-CN': '网关信息', en: 'Gateway info' },
  'debug.forged_test': { 'zh-CN': '伪造身份头测试', en: 'Forge identity header test' },
  'debug.path': { 'zh-CN': '路径', en: 'Path' },
  'debug.query': { 'zh-CN': '查询串', en: 'Query string' },
  'debug.empty': { 'zh-CN': '（空）', en: '(empty)' },
  'debug.identity': { 'zh-CN': '身份', en: 'Identity' },
  'debug.th_header': { 'zh-CN': '请求头', en: 'Header' },
  'debug.th_count': { 'zh-CN': '出现次数', en: 'Count' },
  'debug.forged_count': {
    'zh-CN': 'X-Trim-Userid 出现 {n} 次，',
    en: 'X-Trim-Userid appeared {n} times — ',
  },
  'debug.forged_kept': {
    'zh-CN': '网关保留了客户端伪造的副本（需要依赖重复头拒绝）。',
    en: "the gateway kept the client's forged copy (duplicate-header rejection is required).",
  },
  'debug.forged_stripped': {
    'zh-CN': '网关覆盖或剥离了客户端伪造的头。',
    en: 'the gateway overwrote or stripped the forged header.',
  },
  'debug.range_head': { 'zh-CN': '开头 1 KiB', en: 'First 1 KiB' },
  'debug.range_middle': { 'zh-CN': '中间 1 MiB', en: 'Middle 1 MiB' },
  'debug.range_tail': { 'zh-CN': '尾部 1 KiB', en: 'Last 1 KiB' },
  'debug.range_eof': { 'zh-CN': '超出 EOF', en: 'Beyond EOF' },
  'debug.range_probe': { 'zh-CN': 'Range 探针', en: 'Range probe' },
  'debug.testing': { 'zh-CN': '测试中…', en: 'Testing…' },
  'debug.test_64mib': { 'zh-CN': '测试 64 MiB 文件', en: 'Test with a 64 MiB file' },
  'debug.range_hint': {
    'zh-CN': '判断网关是否原样转发 206/Range、是否缓冲响应。首字节耗时明显接近总耗时说明整段被缓冲。',
    en: 'Checks whether the gateway forwards 206/Range untouched and whether it buffers responses. A first-byte time close to the total means the whole body was buffered.',
  },
  'debug.th_case': { 'zh-CN': '用例', en: 'Case' },
  'debug.th_ttfb': { 'zh-CN': '首字节 ms', en: 'TTFB ms' },
  'debug.th_total_ms': { 'zh-CN': '总耗时 ms', en: 'Total ms' },
  'debug.th_bytes': { 'zh-CN': '字节', en: 'Bytes' },
  'debug.probes': { 'zh-CN': '探针', en: 'Probes' },
  'debug.running': { 'zh-CN': '运行中…', en: 'Running…' },
  'debug.run_all': { 'zh-CN': '运行全部探针', en: 'Run all probes' },
  'debug.export_report': { 'zh-CN': '导出报告', en: 'Export report' },
  'debug.not_run': { 'zh-CN': '尚未运行。', en: 'Not run yet.' },
  'debug.th_name': { 'zh-CN': '名称', en: 'Name' },
  'debug.th_result': { 'zh-CN': '结果', en: 'Result' },
  'debug.th_data': { 'zh-CN': '数据', en: 'Data' },
  'debug.need_desktop_dir': {
    'zh-CN': '请在飞牛桌面内打开本应用后再选择目录。',
    en: 'Open the app inside the fnOS desktop before picking a folder.',
  },
  'debug.acl_probe': { 'zh-CN': '文件授权探针', en: 'File grant probe' },
  'debug.pick_fnos_dir': { 'zh-CN': '选择飞牛目录', en: 'Pick an fnOS folder' },
  'debug.not_in_desktop': {
    'zh-CN': '当前不在飞牛桌面内，目录选择不可用。',
    en: 'Not inside the fnOS desktop; folder picking is unavailable.',
  },
  'debug.picked': { 'zh-CN': '已选择：', en: 'Picked: ' },
  'debug.granted_dirs': {
    'zh-CN': '该用户的授权目录',
    en: "This user's granted folders",
  },
  'debug.th_path': { 'zh-CN': '路径', en: 'Path' },
  'debug.th_readable': { 'zh-CN': '可读', en: 'Read' },
  'debug.th_writable': { 'zh-CN': '可写', en: 'Write' },
  'debug.th_deletable': { 'zh-CN': '可删', en: 'Delete' },
  'debug.th_in_grants': { 'zh-CN': '授权集合内', en: 'In grants' },
  'debug.semantic_paths': { 'zh-CN': '显示路径', en: 'Display paths' },
  'debug.writable_yes': {
    'zh-CN': '可写：是（可以下载到这个目录）',
    en: 'Writable: yes (downloads may target this folder)',
  },
  'debug.writable_no': { 'zh-CN': '可写：否（{reason}）', en: 'Writable: no ({reason})' },
  'debug.need_desktop_file': {
    'zh-CN': '请在飞牛桌面内打开本应用后再选择文件。',
    en: 'Open the app inside the fnOS desktop before picking a file.',
  },
  'debug.upload_probe': { 'zh-CN': '上传探针', en: 'Upload probe' },
  'debug.bind_first': {
    'zh-CN': '先绑定 PikPak 账号再上传。',
    en: 'Bind a PikPak account before uploading.',
  },
  'debug.parent_id_label': {
    'zh-CN': '目标文件夹 id（留空为根目录）',
    en: 'Target folder id (empty = root)',
  },
  'debug.uploading': { 'zh-CN': '上传中…', en: 'Uploading…' },
  'debug.upload_generated': {
    'zh-CN': '上传生成文件（{mib} MiB）',
    en: 'Upload the generated file ({mib} MiB)',
  },
  'debug.upload_fnos_file': { 'zh-CN': '上传飞牛文件', en: 'Upload an fnOS file' },
  'debug.dt_file': { 'zh-CN': '文件', en: 'File' },
  'debug.byte_count': { 'zh-CN': '{n} 字节', en: '{n} bytes' },
  'debug.dt_gcid_ms': { 'zh-CN': 'GCID 耗时', en: 'GCID time' },
  'debug.dt_instant': { 'zh-CN': '秒传', en: 'Instant upload' },
  'debug.instant_yes': { 'zh-CN': '是（无需上传）', en: 'Yes (nothing to upload)' },
  'debug.instant_no': { 'zh-CN': '否', en: 'No' },
  'debug.dt_param_keys': { 'zh-CN': 'params 键', en: 'params keys' },
  'debug.dt_upload_ms': { 'zh-CN': '上传耗时', en: 'Upload time' },
  'debug.dt_wait_ms': { 'zh-CN': '等待完成', en: 'Wait for completion' },
  'debug.dt_final': { 'zh-CN': '最终状态', en: 'Final state' },
  'debug.id_paren': { 'zh-CN': '（{id}）', en: ' ({id})' },

  // ---- 桌面客户端令牌 / Desktop device tokens ----
  'settings.desktop_tokens.title': { 'zh-CN': '桌面客户端', en: 'Desktop clients' },
  'settings.desktop_tokens.hint': {
    'zh-CN':
      '桌面客户端通过设备令牌连接服务端。每个设备生成一枚令牌，覆盖当前及以后新增的全部 PikPak 账号。生成的令牌只会显示一次，请妥善保存。',
    en: 'Desktop clients connect with a device token. One token per device covers all of your PikPak accounts, now and in the future. The generated token is shown only once, so keep it safe.',
  },
  'settings.desktop_tokens.name_label': { 'zh-CN': '设备名称', en: 'Device name' },
  'settings.desktop_tokens.name_placeholder': { 'zh-CN': '例如：家里的 MacBook', en: 'e.g. MacBook at home' },
  'settings.desktop_tokens.name_required': {
    'zh-CN': '请输入设备名称（1-64 个字符）',
    en: 'Enter a device name (1-64 characters)',
  },
  'settings.desktop_tokens.create': { 'zh-CN': '生成令牌', en: 'Create token' },
  'settings.desktop_tokens.creating': { 'zh-CN': '生成中…', en: 'Creating…' },
  'settings.desktop_tokens.created_title': { 'zh-CN': '设备令牌已生成', en: 'Device token created' },
  'settings.desktop_tokens.created_notice': {
    'zh-CN': '令牌明文只显示一次，请立即复制到客户端；关闭后无法再次查看',
    en: 'The token is shown only once. Copy it to the client now; it cannot be viewed again after closing.',
  },
  'settings.desktop_tokens.copy': { 'zh-CN': '复制令牌', en: 'Copy token' },
  'settings.desktop_tokens.copied': { 'zh-CN': '已复制', en: 'Copied' },
  'settings.desktop_tokens.copy_failed': {
    'zh-CN': '复制失败，请手动选中令牌复制',
    en: 'Copy failed. Select the token and copy it manually.',
  },
  'settings.desktop_tokens.close': { 'zh-CN': '关闭', en: 'Close' },
  'settings.desktop_tokens.empty': {
    'zh-CN': '尚未生成设备令牌。桌面客户端需要令牌才能连接',
    en: 'No device tokens yet. The desktop client needs a token to connect.',
  },
  'settings.desktop_tokens.loading': { 'zh-CN': '加载中…', en: 'Loading…' },
  'settings.desktop_tokens.col_name': { 'zh-CN': '设备名', en: 'Device' },
  'settings.desktop_tokens.col_state': { 'zh-CN': '状态', en: 'Status' },
  'settings.desktop_tokens.col_created': { 'zh-CN': '创建时间', en: 'Created' },
  'settings.desktop_tokens.col_expires': { 'zh-CN': '到期时间', en: 'Expires' },
  'settings.desktop_tokens.col_last_used': { 'zh-CN': '最后使用', en: 'Last used' },
  'settings.desktop_tokens.col_actions': { 'zh-CN': '操作', en: 'Actions' },
  'settings.desktop_tokens.state_active': { 'zh-CN': '正常', en: 'Active' },
  'settings.desktop_tokens.state_expiring': { 'zh-CN': '即将到期', en: 'Expiring soon' },
  'settings.desktop_tokens.state_expired': { 'zh-CN': '已过期', en: 'Expired' },
  'settings.desktop_tokens.rotate': { 'zh-CN': '重新生成', en: 'Regenerate' },
  'settings.desktop_tokens.revoke': { 'zh-CN': '撤销', en: 'Revoke' },
  'settings.desktop_tokens.rotate_confirm': {
    'zh-CN': '重新生成会立即撤销旧令牌，确定继续？',
    en: 'Regenerating revokes the old token immediately. Continue?',
  },
  'settings.desktop_tokens.revoke_confirm': {
    'zh-CN': '撤销后该设备将立即无法访问，确定撤销？',
    en: 'Revoking blocks this device immediately. Continue?',
  },
  'settings.desktop_tokens.last_used_none': { 'zh-CN': '从未使用', en: 'Never used' },

  // ---- 桌面客户端连接 / Desktop connect ----
  'desktop.connect.title': { 'zh-CN': '连接 PikPak 服务器', en: 'Connect to PikPak server' },
  'desktop.connect.hint': {
    'zh-CN': '输入飞牛 NAS 上 PikPak 服务端的地址，以及飞牛网页「设置 → 桌面客户端」中生成的设备令牌。',
    en: 'Enter the PikPak server address on your fnOS NAS and a device token created under Settings → Desktop clients in the fnOS web UI.',
  },
  'desktop.connect.server_label': { 'zh-CN': '服务器地址', en: 'Server address' },
  'desktop.connect.token_label': { 'zh-CN': '设备令牌', en: 'Device token' },
  'desktop.connect.submit': { 'zh-CN': '连接服务器', en: 'Connect' },
  'desktop.connect.connecting': { 'zh-CN': '正在连接…', en: 'Connecting…' },
  'desktop.connect.invalid_url': {
    'zh-CN': '请输入以 http:// 或 https:// 开头的服务器地址',
    en: 'Enter a server address starting with http:// or https://',
  },
  'desktop.connect.token_required': { 'zh-CN': '请输入设备令牌', en: 'Enter the device token' },
  'desktop.gate.loading': { 'zh-CN': '正在连接…', en: 'Connecting…' },
  'desktop.gate.auth_required': {
    'zh-CN': '设备令牌已失效，请在飞牛网页端重新生成',
    en: 'The device token is no longer valid. Create a new one in the fnOS web UI.',
  },

  // ---- 桌面客户端设置卡片 / Desktop settings card ----
  'desktop.settings.title': { 'zh-CN': '桌面客户端', en: 'Desktop client' },
  'desktop.settings.server': { 'zh-CN': '服务器地址', en: 'Server address' },
  'desktop.settings.client_version': { 'zh-CN': '客户端版本', en: 'Client version' },
  'desktop.settings.token_name': { 'zh-CN': '令牌名称', en: 'Token name' },
  'desktop.settings.token_expires': { 'zh-CN': '令牌到期时间', en: 'Token expires' },
  'desktop.settings.token_state_active': { 'zh-CN': '正常', en: 'Active' },
  'desktop.settings.token_state_expiring': { 'zh-CN': '即将到期', en: 'Expiring soon' },
  'desktop.settings.token_state_expired': { 'zh-CN': '已过期', en: 'Expired' },
  'desktop.settings.token_warn': {
    'zh-CN': '设备令牌已过期或即将过期，请在飞牛网页端重新生成令牌后再连接',
    en: 'The device token is expired or expiring soon. Regenerate it in the fnOS web UI before reconnecting.',
  },
  'desktop.settings.check_update': { 'zh-CN': '检查更新', en: 'Check for updates' },
  'desktop.settings.checking': { 'zh-CN': '检查中…', en: 'Checking…' },
  'desktop.settings.up_to_date': { 'zh-CN': '已是最新版本', en: 'You are up to date' },
  'desktop.settings.feed_not_configured': {
    'zh-CN': '未配置更新源，请从 GitHub Releases 下载新版本',
    en: 'Update feed is not configured. Download new versions from GitHub Releases.',
  },
  'desktop.settings.update_failed': {
    'zh-CN': '检查更新失败：{reason}',
    en: 'Update check failed: {reason}',
  },
  'desktop.settings.update_available': { 'zh-CN': '发现新版本 {version}', en: 'New version {version} available' },
  'desktop.settings.open_download': { 'zh-CN': '打开下载页', en: 'Open download page' },
  'desktop.settings.disconnect': { 'zh-CN': '断开连接', en: 'Disconnect' },
  'desktop.settings.disconnect_confirm': {
    'zh-CN': '断开后需要重新输入设备令牌才能连接，确定断开？',
    en: 'You will need to enter the device token again to reconnect. Disconnect?',
  },
  'desktop.settings.backup_note': {
    'zh-CN': '桌面客户端不操作本机文件，备份导出/导入请在飞牛网页端操作',
    en: 'The desktop client does not touch local files. Export/import backups in the fnOS web UI.',
  },
  'desktop.settings.cache_note': {
    'zh-CN': '桌面客户端不操作本机文件，缓存导出/导入请在飞牛网页端操作',
    en: 'The desktop client does not touch local files. Export/import the cache in the fnOS web UI.',
  },

  // ---- 服务端路径浏览器 / Server path browser ----
  'serverBrowser.close': { 'zh-CN': '关闭', en: 'Close' },
  'serverBrowser.up': { 'zh-CN': '上一级', en: 'Up' },
  'serverBrowser.roots': { 'zh-CN': '选择服务端目录', en: 'Choose a server folder' },
  'serverBrowser.path_hint': {
    'zh-CN': '点击根目录浏览服务端路径',
    en: 'Pick a root folder to browse server paths',
  },
  'serverBrowser.loading': { 'zh-CN': '加载中…', en: 'Loading…' },
  'serverBrowser.empty': { 'zh-CN': '当前目录为空', en: 'This folder is empty' },
  'serverBrowser.pick_files': { 'zh-CN': '上传所选 ({n})', en: 'Upload selected ({n})' },
  'serverBrowser.pick_dir': { 'zh-CN': '选择此目录', en: 'Use this folder' },
  'logs.settings_title': { 'zh-CN': '运行日志', en: 'Logs' },
  'logs.settings_hint': {
    'zh-CN': '查看最近 7 天内与当前账号相关的运行日志，可按请求编号串联同一次操作的前后台事件。',
    en: 'View the last 7 days of events for your own account, and follow one request across HTTP and background tasks by its request ID.',
  },
  'logs.settings_button': { 'zh-CN': '查看日志', en: 'View logs' },
  'logs.title': { 'zh-CN': '运行日志', en: 'Logs' },
  'logs.hint': {
    'zh-CN': '仅显示当前账号最近 7 天的日志，敏感字段在保存前已脱敏。点击一行查看详情，点击请求编号查看同一次请求的完整时序。',
    en: 'Only your own logs from the last 7 days are shown; sensitive fields are redacted before storage. Click a row for details or a request ID for its full timeline.',
  },
  'logs.refresh': { 'zh-CN': '刷新', en: 'Refresh' },
  'logs.level': { 'zh-CN': '级别', en: 'Level' },
  'logs.level_all': { 'zh-CN': '全部级别', en: 'All levels' },
  'logs.keyword': { 'zh-CN': '关键字', en: 'Keyword' },
  'logs.keyword_placeholder': { 'zh-CN': '消息关键字', en: 'Message keyword' },
  'logs.request_id': { 'zh-CN': '请求编号', en: 'Request ID' },
  'logs.request_id_placeholder': { 'zh-CN': '按请求编号精确查询', en: 'Exact request ID' },
  'logs.task_id': { 'zh-CN': '任务编号', en: 'Task ID' },
  'logs.task_id_placeholder': { 'zh-CN': 'PikPak 任务编号', en: 'PikPak task ID' },
  'logs.search': { 'zh-CN': '查询', en: 'Search' },
  'logs.reset': { 'zh-CN': '重置', en: 'Reset' },
  'logs.timeline_hint': {
    'zh-CN': '正在按请求 {id} 显示完整时序（从早到晚）。',
    en: 'Showing the full timeline for request {id} (oldest first).',
  },
  'logs.empty': { 'zh-CN': '没有符合条件的日志', en: 'No matching logs' },
  'logs.th_time': { 'zh-CN': '时间', en: 'Time' },
  'logs.th_level': { 'zh-CN': '级别', en: 'Level' },
  'logs.th_event': { 'zh-CN': '事件', en: 'Event' },
  'logs.th_request': { 'zh-CN': '请求 / 任务', en: 'Request / Task' },
  'logs.trace_request': { 'zh-CN': '查看同一请求的全部日志', en: 'View all logs for this request' },
  'logs.load_more': { 'zh-CN': '加载更早的日志', en: 'Load older logs' },
}

// errorMessages turns protocol error codes into copy. A code the table does not
// know falls back to the server's own message, which is already human-written.
const errorMessages: Record<string, Entry> = {
  pikpak_reauth_required: {
    'zh-CN': 'PikPak 授权已失效，请重新绑定账号',
    en: 'PikPak authorization expired. Link the account again.',
  },
  no_active_account: {
    'zh-CN': '没有可用的 PikPak 账号，请重新授权或绑定',
    en: 'No usable PikPak account. Authorize or link one again.',
  },
  // The server's message for this code lists each account's own reason; the
  // toast shows this summary and keeps that list under 详情.
  all_accounts_failed: {
    'zh-CN': '所有账号都无法完成该操作',
    en: 'None of the linked accounts could complete this action.',
  },
  not_bound: { 'zh-CN': '尚未绑定 PikPak 账号', en: 'No PikPak account linked' },
  daily_limit_reached: {
    'zh-CN': '离线任务每日额度已用完，请明天再试',
    en: 'The daily offline-task quota is used up. Try again tomorrow.',
  },
  forbidden: { 'zh-CN': '没有权限执行该操作', en: 'Not allowed' },
  not_found: { 'zh-CN': '目标不存在或已被删除', en: 'Not found, or already deleted' },
  fnos_unavailable: { 'zh-CN': '飞牛文件服务不可用', en: 'fnOS file service unavailable' },
  pikpak_error: { 'zh-CN': 'PikPak 接口返回错误', en: 'PikPak returned an error' },
  fnos_error: { 'zh-CN': '飞牛接口返回错误', en: 'fnOS returned an error' },
  internal: { 'zh-CN': '服务内部错误，请稍后重试', en: 'Internal error. Try again later.' },
  unsupported_media_type: { 'zh-CN': '请求格式不受支持', en: 'Unsupported request format' },
  bad_json: { 'zh-CN': '请求内容不是合法的 JSON', en: 'Request body is not valid JSON' },
  invalid_setting: { 'zh-CN': '设置项的值不合法', en: 'Invalid setting value' },
  unknown_setting: { 'zh-CN': '未知的设置项', en: 'Unknown setting' },
  not_user_setting: { 'zh-CN': '该设置项属于全局设置', en: 'This setting is app-wide' },
  empty_query: { 'zh-CN': '请输入搜索关键词', en: 'Enter a keyword' },
  search_key_missing: {
    'zh-CN': '全网搜索需要先在参数设置里填写搜索 API Key',
    en: 'Web search needs a search API key in Settings',
  },
  search_key_rejected: {
    'zh-CN': '搜索 API Key 无效，请在参数设置里检查',
    en: 'The search API key was rejected. Check it in Settings.',
  },
  search_failed: {
    'zh-CN': '搜索服务暂时不可用，请稍后重试',
    en: 'The search service is unavailable. Try again later.',
  },
  backup_passphrase_wrong: {
    'zh-CN': '备份口令不正确',
    en: 'Incorrect backup passphrase',
  },
  backup_passphrase_required: {
    'zh-CN': '请输入备份口令',
    en: 'Enter the backup passphrase',
  },
  backup_passphrase_short: {
    'zh-CN': '口令至少 8 位',
    en: 'The passphrase must be at least 8 characters',
  },
  token_required: { 'zh-CN': '缺少设备令牌', en: 'Device token required' },
  invalid_token: { 'zh-CN': '设备令牌无效', en: 'Invalid device token' },
  token_expired: { 'zh-CN': '设备令牌已过期', en: 'Device token expired' },
  token_revoked: { 'zh-CN': '设备令牌已撤销', en: 'Device token revoked' },
  scope_forbidden: { 'zh-CN': '设备令牌权限不足', en: 'Device token lacks permission' },
  user_inactive: {
    'zh-CN': '飞牛用户不可用或已停用',
    en: 'fnOS user is inactive or disabled',
  },
  user_status_unavailable: {
    'zh-CN': '无法确认飞牛用户状态，请稍后重试',
    en: 'Unable to verify the fnOS user status. Try again later.',
  },
  client_version_required: { 'zh-CN': '缺少客户端版本', en: 'Client version required' },
  client_too_old: {
    'zh-CN': '客户端版本过低，请升级桌面客户端',
    en: 'Client version is too old. Upgrade the desktop client.',
  },
  server_too_old: {
    'zh-CN': '服务端版本过低，请升级飞牛应用',
    en: 'Server version is too old. Upgrade the fnOS app.',
  },
  incompatible_version: {
    'zh-CN': '客户端与服务端版本不兼容',
    en: 'Client and server versions are incompatible',
  },
  not_connected: { 'zh-CN': '尚未连接服务器', en: 'Not connected to a server' },
  server_unreachable: {
    'zh-CN': '无法连接服务器：请检查服务器地址、端口或反向代理；旧版飞牛应用需升级到 2.8.0 才有 CS 入口',
    en: 'Server unreachable. Check the address, port, or reverse proxy; fnOS apps older than 2.8.0 have no CS listener and need upgrading.',
  },
  invalid_url: { 'zh-CN': '服务器地址无效', en: 'Invalid server URL' },
  upstream_error: { 'zh-CN': '上游服务错误', en: 'Upstream error' },
  bad_name: {
    'zh-CN': '设备名称不能为空且不超过 64 个字符',
    en: 'Device name must be 1-64 characters',
  },
}

// setLang/getLang keep one process-wide language so modules outside the React
// tree (api.ts turns error codes into copy) agree with the shell.
let current: Lang = 'zh-CN'

export function setLang(lang: Lang) {
  current = lang
}

export function getLang(): Lang {
  return current
}

export function errorText(code: string, lang: Lang = current): string | undefined {
  return errorMessages[code]?.[lang]
}

type T = (key: keyof typeof messages | string) => string

export function makeT(lang: Lang): T {
  return (key: string) => messages[key]?.[lang] ?? key
}

// detectLang prefers the language fnOS reports, then the browser, then zh-CN.
export function detectLang(): Lang {
  const tag = document.documentElement.lang || navigator.language
  return tag.toLowerCase().startsWith('en') ? 'en' : 'zh-CN'
}
