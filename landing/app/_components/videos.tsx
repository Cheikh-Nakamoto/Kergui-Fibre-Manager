import { videoJsonLd } from '../../lib/videos';
import { DownloadIcon } from './icons';
import { VideoTabs } from './video-tabs';

// « Kergui en vidéo » (issue #182): the YouTube Shorts, in two tabs. The
// section and its JSON-LD render on the server; only the tabs and the player
// (a façade: no iframe until a card is played) run in the browser.
export function Videos() {
  return (
    <section id="videos" className="sec videos" aria-labelledby="videos-title">
      <script
        type="application/ld+json"
        // Escaped so no title can close the script tag.
        dangerouslySetInnerHTML={{ __html: JSON.stringify(videoJsonLd()).replace(/</g, '\\u003c') }}
      />
      <div className="wrap stack">
        <div className="sec-head rv rv-up">
          <p className="eyebrow">[ EN VIDÉO ]</p>
          <h2 id="videos-title" className="big-title">
            Kergui <em>en vidéo</em>
          </h2>
          <p className="sec-lead">Une idée par vidéo, en moins d’une minute.</p>
        </div>
        <VideoTabs />
        <div className="videos-cta">
          <a className="k-btn tall" href="/telecharger">
            <DownloadIcon size={20} width={2.4} />
            Télécharger Kergui (Android)
          </a>
          <p>Gratuit pour commencer. Testé sur la box fibre ZTE ZXHN F6600P.</p>
        </div>
      </div>
    </section>
  );
}
