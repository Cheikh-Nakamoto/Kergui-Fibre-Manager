'use client';

import { useEffect, useRef, useState } from 'react';
import type { KeyboardEvent, SyntheticEvent } from 'react';
import {
  IFRAME_ALLOW,
  IFRAME_REFERRER_POLICY,
  VIDEO_TABS,
  embedUrl,
  thumbnailUrl,
  visibleVideos,
  type Video,
  type VideoTab,
} from '../../lib/videos';
import { PlayIcon } from './icons';

// The tabs, the cards and the player of « Kergui en vidéo ». A card shows the
// thumbnail only; the iframe exists while the dialog is open, so closing it
// stops the video. The focus goes back to the card that opened it.
export function VideoTabs() {
  const [tab, setTab] = useState<VideoTab>(VIDEO_TABS[0].key);
  const [playing, setPlaying] = useState<Video | null>(null);
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const opener = useRef<HTMLButtonElement | null>(null);
  const dialog = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const d = dialog.current;
    if (playing && d && !d.open) d.showModal();
  }, [playing]);

  function onTabKey(e: KeyboardEvent<HTMLButtonElement>, i: number) {
    const n = VIDEO_TABS.length;
    let next = -1;
    if (e.key === 'ArrowRight') next = (i + 1) % n;
    else if (e.key === 'ArrowLeft') next = (i - 1 + n) % n;
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = n - 1;
    if (next < 0) return;
    e.preventDefault();
    const key = VIDEO_TABS[next].key;
    setTab(key);
    tabRefs.current[key]?.focus();
  }

  function play(v: Video, card: HTMLButtonElement) {
    opener.current = card;
    setPlaying(v);
  }

  // Escape, « Fermer » and a click on the backdrop all end here.
  function onClose() {
    setPlaying(null);
    opener.current?.focus();
  }

  return (
    <div className="videos-tabs">
      <div role="tablist" aria-label="Vidéos Kergui" className="videos-tablist">
        {VIDEO_TABS.map((t, i) => (
          <button
            key={t.key}
            ref={(el) => {
              tabRefs.current[t.key] = el;
            }}
            type="button"
            role="tab"
            id={`videos-tab-${t.key}`}
            aria-controls={`videos-panel-${t.key}`}
            aria-selected={tab === t.key}
            tabIndex={tab === t.key ? 0 : -1}
            className="videos-tab"
            onClick={() => setTab(t.key)}
            onKeyDown={(e) => onTabKey(e, i)}
          >
            {t.label}
          </button>
        ))}
      </div>
      {VIDEO_TABS.map((t) => (
        <div
          key={t.key}
          role="tabpanel"
          id={`videos-panel-${t.key}`}
          aria-labelledby={`videos-tab-${t.key}`}
          hidden={tab !== t.key}
          className="videos-panel"
        >
          <ul className="videos-grid">
            {visibleVideos(t.key).map((v) => (
              <li key={v.id}>
                <button type="button" className="videos-card" aria-label={`Lire : ${v.title}`} onClick={(e) => play(v, e.currentTarget)}>
                  <span className="videos-thumb">
                    {/* eslint-disable-next-line @next/next/no-img-element -- a remote YouTube thumbnail, with a fallback */}
                    <img
                      src={thumbnailUrl(v.id, 'vertical')}
                      alt=""
                      loading="lazy"
                      decoding="async"
                      onError={(e) => fallback(e, v.id)}
                      onLoad={(e) => {
                        // YouTube answers a missing oar2.jpg with a 120×90 grey image.
                        if (e.currentTarget.naturalWidth <= 120) fallback(e, v.id);
                      }}
                    />
                    <span className="videos-play" aria-hidden="true">
                      <PlayIcon size={22} />
                    </span>
                  </span>
                  <span className="videos-title">{keepWifi(v.short)}</span>
                </button>
              </li>
            ))}
          </ul>
          <a className="videos-playlist" href={t.playlist} target="_blank" rel="noopener noreferrer">
            Voir toute la playlist sur YouTube
          </a>
        </div>
      ))}
      <dialog
        ref={dialog}
        className="videos-dialog"
        aria-label={playing?.title ?? 'Vidéo'}
        onClose={onClose}
        onClick={(e) => {
          if (e.target === e.currentTarget) e.currentTarget.close();
        }}
      >
        {playing ? (
          <div className="videos-dialog-body">
            <button type="button" className="videos-close" aria-label="Fermer la vidéo" onClick={() => dialog.current?.close()}>
              Fermer
            </button>
            <div className="videos-frame">
              <iframe
                src={embedUrl(playing.id)}
                title={playing.title}
                allow={IFRAME_ALLOW}
                allowFullScreen
                referrerPolicy={IFRAME_REFERRER_POLICY}
              />
            </div>
          </div>
        ) : null}
      </dialog>
    </div>
  );
}

// « Wi-Fi » never breaks at its hyphen: a narrow card would show « Wi- / Fi ».
function keepWifi(text: string) {
  return text.split(/(Wi-Fi)/).map((part, i) =>
    part === 'Wi-Fi' ? (
      <span key={i} className="videos-nowrap">
        {part}
      </span>
    ) : (
      part
    ),
  );
}

function fallback(e: SyntheticEvent<HTMLImageElement>, id: string) {
  const hq = thumbnailUrl(id, 'hq');
  if (!e.currentTarget.src.endsWith(hq)) e.currentTarget.src = hq;
}
