import { describe, expect, it } from 'vitest'
import { appendResults, hasMorePages, highlightTerms, shareCount, shareURL } from './search'

describe('highlightTerms', () => {
  it('marks every occurrence of the keyword, ignoring case', () => {
    expect(highlightTerms('PikPak 分享 PikPak', 'pikpak')).toEqual([
      { text: 'PikPak', hit: true },
      { text: ' 分享 ', hit: false },
      { text: 'PikPak', hit: true },
    ])
  })

  it('splits a multi-word query and marks each word', () => {
    expect(highlightTerms('云盘 电影 云盘', '电影 云盘')).toEqual([
      { text: '云盘', hit: true },
      { text: ' ', hit: false },
      { text: '电影', hit: true },
      { text: ' ', hit: false },
      { text: '云盘', hit: true },
    ])
  })

  it('prefers the longer term when one is a prefix of another', () => {
    expect(highlightTerms('分享收藏夹', '分享 分享收藏夹')).toEqual([
      { text: '分享收藏夹', hit: true },
    ])
  })

  it('treats regex characters literally', () => {
    expect(highlightTerms('a+b aab', 'a+b')).toEqual([
      { text: 'a+b', hit: true },
      { text: ' aab', hit: false },
    ])
  })

  it('returns the text unchanged without a keyword', () => {
    expect(highlightTerms('普通文本', '  ')).toEqual([{ text: '普通文本', hit: false }])
  })
})

describe('appendResults', () => {
  const hit = (url: string) => ({ title: url, url, snippet: '' })

  it('keeps the pages in the order they arrived', () => {
    const got = appendResults([hit('a'), hit('b')], [hit('c')])
    expect(got.map((r) => r.url)).toEqual(['a', 'b', 'c'])
  })

  it('drops a result the earlier pages already showed', () => {
    // A provider sometimes repeats a hit across pages; the list shows it once.
    const got = appendResults([hit('a'), hit('b')], [hit('b'), hit('c')])
    expect(got.map((r) => r.url)).toEqual(['a', 'b', 'c'])
  })

  it('shows a share once even when two PikPak hosts served it', () => {
    const got = appendResults(
      [hit('https://mypikpak.com/s/VN1')],
      [hit('https://mypikpak.net/s/VN1'), hit('https://mypikpak.com/s/VN2')],
    )
    expect(got.map((r) => r.url)).toEqual(['https://mypikpak.com/s/VN1', 'https://mypikpak.com/s/VN2'])
  })

  it('drops a wrapped share the earlier pages already showed', () => {
    // A provider redirect carries a different token each time, so the address
    // it displayed is what tells the two entries apart.
    const share = (url: string, display: string) => ({
      title: display,
      url,
      snippet: '',
      wrapped: true,
      display,
    })
    const got = appendResults(
      [share('https://www.google.com/goto?url=CAESa', 'mypikpak.com/s/VN9')],
      [share('https://www.google.com/goto?url=CAESb', 'mypikpak.com/s/VN9')],
    )
    expect(got).toHaveLength(1)
  })
})

describe('shareURL', () => {
  const id = 'VOzKdR-2i9kQWNDeg0O6kQGuo2'

  it('returns the share a PikPak address points at', () => {
    expect(shareURL(`https://mypikpak.com/s/${id}?pwd=abcd`)).toBe(`https://mypikpak.com/s/${id}`)
    expect(shareURL(`https://www.mypikpak.net/s/${id}`)).toBe(`https://mypikpak.net/s/${id}`)
  })

  it('is empty for a page the share browser cannot open', () => {
    expect(shareURL('https://www.google.com/goto?url=CAESa')).toBe('')
    expect(shareURL('https://mypikpak.com/')).toBe('')
    expect(shareURL(`https://wrong.example.com/s/${id}`)).toBe('')
    expect(shareURL('not a url')).toBe('')
  })
})

describe('shareCount', () => {
  it('counts only the results the server marked as shares', () => {
    const got = shareCount([
      { title: '首页', url: 'https://mypikpak.com/', snippet: '' },
      { title: '分享', url: 'https://mypikpak.com/s/VN1', snippet: '', share: true },
      { title: '另一个分享', url: 'https://mypikpak.net/s/VN2', snippet: '', share: true },
    ])
    expect(got).toBe(2)
  })
})

describe('hasMorePages', () => {
  it('asks for another page while results keep coming', () => {
    expect(hasMorePages(1, 20, 10)).toBe(true)
  })

  it('stops at the provider’s last page', () => {
    expect(hasMorePages(10, 20, 10)).toBe(false)
  })

  it('stops when a page came back empty', () => {
    expect(hasMorePages(3, 0, 10)).toBe(false)
  })
})
