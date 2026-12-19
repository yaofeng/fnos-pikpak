// StatusBar is the footer every file page shows: how many entries are listed
// and how many are selected. One copy so the wording cannot drift between
// 我的文件, the favourites and a share.
import { getLang, makeT } from '../i18n'

export default function StatusBar({ selected, total }: { selected: number; total: number }) {
  const t = makeT(getLang())
  return (
    <div className={selected > 0 ? 'status-bar has-selection' : 'status-bar'}>
      <span>
        {selected > 0
          ? t('statusbar.selected_of').replace('{n}', String(selected)).replace('{total}', String(total))
          : t('statusbar.total').replace('{n}', String(total))}
      </span>
    </div>
  )
}
