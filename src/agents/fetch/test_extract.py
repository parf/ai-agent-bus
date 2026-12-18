"""Readable output and injection-resistant Markdown without remote resources."""
from pathlib import Path
import sys
import unittest
HERE=Path(__file__).resolve().parent;sys.path.insert(0,str(HERE))
from extract import extract,extract_main,WARNING,OUTPUT_MAX
from transport import ContentError


class Extraction(unittest.TestCase):
    def render(self,source,format='text',mime='text/html; charset=utf-8'):
        return extract(source.encode(),mime,format,'https://public.example/page')
    def test_readable_text_and_warning_without_title_or_hidden_content(self):
        page='<head><title>Hidden title</title><script>headSecret</script></head><h1>A heading</h1><p>Hello <b>world</b> &amp; friends.</p><ul><li>One<li>Two</ul><div hidden>hiddenSecret</div><p aria-hidden="true">ariaSecret</p><div style="display: none !important">styleSecret</div><noscript>noSecret</noscript><template><p>templateSecret</p></template>'
        result=self.render(page)
        self.assertEqual(result,WARNING+'A heading\n\nHello world & friends.\n\nOne\n\nTwo')
        self.assertNotIn('Secret',result);self.assertNotIn('title',result)
    def test_markdown_has_safe_links_and_escapes_untrusted_syntax(self):
        page='<base href="http://127.0.0.1/"><h2>Title</h2><p>[x](javascript:alert(1)) <a href="/ok?q=(a)">Good</a> <a href="  JaVaScRiPt:alert(1)">Bad</a> <a href="data:text/html,evil">Data</a> <a href="vbscript:evil">VB</a> &lt;script&gt;</p>'
        result=self.render(page,'markdown')
        self.assertTrue(result.startswith(WARNING+'## Title'))
        self.assertIn('[Good](https://public.example/ok?q=%28a%29)',result)
        self.assertNotIn('](javascript:',result);self.assertNotIn('](data:',result);self.assertNotIn('](vbscript:',result)
        self.assertIn('\\[x\\]\\(javascript:',result);self.assertIn('\\<script\\>',result);self.assertNotIn('127.0.0.1',result)
    def test_entities_are_decoded_once_and_blocks_do_not_join_words(self):
        self.assertEqual(self.render('<p>one</p><p>two &amp;lt;b&amp;gt;</p>'),WARNING+'one\n\ntwo &lt;b&gt;')
        self.assertEqual(self.render('<p>hel<b>lo</b> world</p>'),WARNING+'hello world')
    def test_hidden_ancestor_cannot_be_popped_by_malformed_optional_tags(self):
        result=self.render('<p>visible</p><template><li>secret<li>moreSecret</template><p>after</p>')
        self.assertEqual(result,WARNING+'visible\n\nafter')
    def test_plaintext_charset_and_bom_are_explicit(self):
        self.assertEqual(extract(b'\xef\xbb\xbfhello','text/plain','text','https://public.example/'),WARNING+'hello')
        self.assertEqual(extract('é'.encode(),'text/plain; charset=iso-8859-1','text','https://public.example/'),WARNING+'Ã©')
        self.assertEqual(extract(b'\xe9','text/plain; charset=windows-1252','text','https://public.example/'),WARNING+'é')
        for body,mime in [(b'\xef\xbb\xbfhello','text/plain; charset=latin1'),(b'\xff','text/plain'),(b'x','application/octet-stream'),(b'x','text/plain; charset=utf-16')]:
            with self.subTest(mime=mime),self.assertRaises(ContentError):extract(body,mime,'text','https://public.example/')
    def test_text_markdown_is_escaped_and_never_becomes_raw_html(self):
        self.assertEqual(self.render('[x](javascript:a) <b>x</b>','markdown','text/markdown'),WARNING+'\\[x\\]\\(javascript:a\\) \\<b\\>x\\</b\\>')
    def test_nesting_nodes_attributes_text_and_output_have_finite_caps(self):
        for source in ('<table>'*65,'<br>'*50001):
            with self.subTest(size=len(source)),self.assertRaises(ContentError):self.render(source)
        with self.assertRaises(ContentError):self.render('x'*(OUTPUT_MAX-len(WARNING)+1),'text','text/plain')
        result=self.render('x'*(OUTPUT_MAX-len(WARNING)),'text','text/plain');self.assertEqual(len(result.encode()),OUTPUT_MAX)
    def test_awkward_page_controls_attributes_and_long_text_degrade(self):
        self.assertEqual(self.render('<p>hello\x0cworld\x1aafter\x00end</p>'),WARNING+'hello world after end')
        self.assertEqual(self.render('<div data-large="'+'x'*20000+'">visible</div>'),WARNING+'visible')
        self.assertEqual(self.render('<p '+' '.join('data-'+str(i)+'="x"' for i in range(100))+'>visible</p>'),WARNING+'visible')
        result=self.render('<pre>'+'x'*100000+'</pre>')
        self.assertIn('[truncated]',result);self.assertLess(len(result.encode()),70000)
    def test_markdown_line_prefixes_do_not_become_fetched_lists_or_fences(self):
        result=self.render('- item\n+ another\n~~~\n1. item\n===\n---','markdown','text/plain')
        for line in result[len(WARNING):].splitlines():self.assertTrue(line.startswith('\\'),line)
    def test_whitespace_work_and_unclosed_tags_are_bounded(self):
        self.assertEqual(self.render('<p>'+' '*65000+'ok</p>'),WARNING+'ok')
        with self.assertRaises(ContentError):self.render('<span>'*10000)



BODY='<p>'+'The article body sentence that carries real content. '*6+'</p><p>Second paragraph with <a href="/more">a link</a> kept.</p>'
CHROME='<nav><a href="/">Home</a> <a href="/a">About</a></nav><div class="cookie-banner">Accept cookies</div>'
FOOTER='<footer>Footer note</footer><div id="related-posts"><a href="/x">Related one</a></div>'


class MainContent(unittest.TestCase):
    def pick(self,page,format='markdown'):
        return extract_main(page.encode(),'text/html',format,'https://public.example/page',warn=False,main=True)
    def test_main_element_keeps_structure_and_drops_its_own_chrome(self):
        page=CHROME+'<main><h1>Title</h1>'+BODY+'<ul><li>one</li></ul><table><tr><td>cell</td></tr></table><pre>code()</pre><aside>Sidebar ad</aside><div class="share-buttons">Share</div></main>'+FOOTER
        text,found=self.pick(page)
        self.assertTrue(found)
        self.assertTrue(text.startswith('# Title'),text)
        for kept in ('[a link](https://public.example/more)','- one','cell','code\\(\\)'):self.assertIn(kept,text)
        for dropped in ('Home','cookies','Sidebar','Share','Footer','Related'):self.assertNotIn(dropped,text)
    def test_single_article_header_stays_but_page_header_goes(self):
        page='<header>Site masthead</header>'+CHROME+'<article><header><h1>Story</h1></header>'+BODY+'<section class="comments">Nice post</section></article>'+FOOTER
        text,found=self.pick(page,'text')
        self.assertTrue(found);self.assertTrue(text.startswith('Story'),text)
        for dropped in ('masthead','Home','Nice post','Footer'):self.assertNotIn(dropped,text)
    def test_density_picks_the_text_block_over_link_lists(self):
        links='<div class="links">'+''.join('<p><a href="/%d">Link number %d with a long title</a></p>'%(i,i) for i in range(40))+'</div>'
        page='<div id="wrap">'+links+'<div class="post-body">'+BODY+'</div></div>'
        text,found=self.pick(page,'text')
        self.assertTrue(found);self.assertTrue(text.startswith('The article body'),text);self.assertNotIn('Link number',text)
    def test_link_heavy_block_loses_to_less_but_plainer_text(self):
        teasers='<div class="teasers">'+''.join('<p>Teaser blurb, read on: <a href="/%d">'%i+'a long headline that is only a link '*3+'</a></p>' for i in range(20))+'</div>'
        page='<div id="wrap">'+teasers+'<div class="post-body">'+BODY+'</div></div>'
        text,found=self.pick(page,'text')
        self.assertTrue(found);self.assertTrue(text.startswith('The article body'),text);self.assertNotIn('Teaser',text)
    def test_class_words_spare_wrappers_and_entry_headers(self):
        text,found=self.pick('<article><header class="entry-header"><h1>Title</h1></header>'+BODY+'</article>')
        self.assertTrue(found);self.assertTrue(text.startswith('# Title'),text)
        text,found=self.pick('<body class="single has-sidebar"><div class="widget post-content widget-share-bar">'+BODY+'</div></body>','text')
        self.assertTrue(found);self.assertTrue(text.startswith('The article body'),text)
    def test_dropped_chrome_leaves_no_markdown_markers(self):
        text,found=self.pick('<main>'+BODY+'<ul class="vector-menu-content"><li><a href="/ar">العربية</a></li></ul><a class="share-link" href="/x">Share</a><h3 class="related">Rel</h3><ul class="menu"><li>m</li></ul><blockquote class="newsletter">n</blockquote></main>')
        self.assertTrue(found);self.assertTrue(text.endswith('[a link](https://public.example/more) kept.'),repr(text[-60:]))
    def test_article_split_across_sibling_blocks_is_kept_whole(self):
        half='<p>'+'Sentence of the story goes here. '*8+'</p>'
        text,found=self.pick('<div id="story"><div>'+half*3+'</div><div>'+half*2+'</div></div>','text')
        self.assertTrue(found);self.assertEqual(text.count('Sentence'),40)
    def test_no_main_block_returns_the_whole_page_unchanged(self):
        for page in ('<div><p>short</p><nav>menu</nav></div>',BODY,'<div><nav>'+BODY+'</nav></div>'):
            with self.subTest(page=page[:30]):
                full=extract(page.encode(),'text/html','text','https://public.example/page',warn=False)
                text,found=extract_main(page.encode(),'text/html','text','https://public.example/page',warn=False,main=True)
                self.assertEqual((text,found),(full,False))
        text,found=extract_main(b'plain words','text/plain','text','https://public.example/',warn=False,main=True)
        self.assertEqual((text,found),('plain words',False))
    def test_without_main_flag_chrome_is_still_rendered(self):
        page=CHROME+'<main>'+BODY+'</main>'
        text,found=extract_main(page.encode(),'text/html','text','https://public.example/page',warn=False)
        self.assertFalse(found);self.assertIn('Home',text);self.assertIn('Accept cookies',text)


if __name__=='__main__':unittest.main()
