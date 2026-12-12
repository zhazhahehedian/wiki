"use client";

import { useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  ExternalLink,
  ImageIcon,
  Maximize2,
} from "lucide-react";
import { apiURL } from "@/lib/api/client";
import type { MatchImage } from "@/lib/api/knowledge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

interface ImageGalleryProps {
  images: MatchImage[];
  title?: string;
  compact?: boolean;
  className?: string;
}

function resolveImageURL(raw: string): string {
  return /^https?:\/\//i.test(raw) ? raw : apiURL(raw);
}

/**
 * Displays authenticated document images returned with a matched chunk or
 * document version, with an accessible lightbox dialog for full inspection.
 */
export function ImageGallery({
  images,
  title = "关联文档图片",
  compact = false,
  className,
}: ImageGalleryProps) {
  const [activeIndex, setActiveIndex] = useState<number | null>(null);
  if (!images.length) return null;

  const active =
    activeIndex !== null && activeIndex >= 0 && activeIndex < images.length
      ? images[activeIndex]
      : null;

  function step(delta: number) {
    setActiveIndex((prev) => {
      if (prev === null) return null;
      return (prev + delta + images.length) % images.length;
    });
  }

  return (
    <div className={cn("space-y-2.5", className)}>
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-xs font-medium text-slate-600">
          <ImageIcon className="size-3.5 text-[#486484]" aria-hidden="true" />
          {title}
        </span>
        <Badge variant="muted" className="tabular-nums">
          {images.length} 张
        </Badge>
      </div>

      <div
        className={cn(
          "grid gap-2.5",
          compact
            ? "grid-cols-2 sm:grid-cols-3"
            : "grid-cols-2 sm:grid-cols-3 md:grid-cols-4",
        )}
      >
        {images.map((img, i) => (
          <button
            key={img.id}
            type="button"
            onClick={() => setActiveIndex(i)}
            aria-label={`查看大图：图片 ${img.index}${img.alt ? `（${img.alt}）` : ""}`}
            className="group relative flex flex-col overflow-hidden rounded-xl border border-slate-200/90 bg-slate-50/70 text-left transition-all hover:border-[#486484]/50 hover:shadow-sm focus-visible:outline-2 focus-visible:outline-primary"
          >
            <div className="relative aspect-[16/10] w-full overflow-hidden bg-slate-100/90">
              {/* Authenticated same-origin /api/v1/knowledge/... image URL */}
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img
                src={resolveImageURL(img.url)}
                alt={img.alt || `文档图片 ${img.index}`}
                loading="lazy"
                className="size-full object-cover transition-transform duration-200 group-hover:scale-[1.03]"
              />
              <span className="tabular-nums absolute left-2 top-2 rounded-md bg-slate-900/70 px-1.5 py-0.5 text-[10px] font-medium text-white backdrop-blur-xs">
                图 {img.index}
              </span>
              <span
                aria-hidden="true"
                className="absolute right-2 top-2 flex size-6 items-center justify-center rounded-md bg-white/90 text-slate-700 opacity-0 shadow-xs transition group-hover:opacity-100"
              >
                <Maximize2 className="size-3.5" />
              </span>
            </div>
            <div className="flex min-w-0 items-center justify-between gap-2 px-2.5 py-1.5 text-[11px] text-slate-600">
              <span className="min-w-0 truncate">
                {img.alt || img.heading || `文档截图 #${img.index}`}
              </span>
              {img.width > 0 && img.height > 0 && (
                <span className="tabular-nums shrink-0 font-mono text-[10px] text-slate-400">
                  {img.width}×{img.height}
                </span>
              )}
            </div>
          </button>
        ))}
      </div>

      <Dialog
        open={active !== null}
        onOpenChange={(open) => {
          if (!open) setActiveIndex(null);
        }}
      >
        <DialogContent className="max-h-[92vh] max-w-4xl gap-0 overflow-hidden p-0">
          {active && (
            <>
              <DialogHeader className="border-b border-slate-100 px-5 py-3.5 pr-12">
                <DialogTitle className="flex flex-wrap items-center gap-2 text-sm font-semibold">
                  <span>图片 {active.index}</span>
                  {active.alt && (
                    <span className="font-normal text-slate-500">
                      · {active.alt}
                    </span>
                  )}
                </DialogTitle>
                <DialogDescription className="flex flex-wrap items-center gap-2 text-xs">
                  {active.heading && <span>{active.heading}</span>}
                  {active.width > 0 && active.height > 0 && (
                    <span className="tabular-nums font-mono">
                      {active.width} × {active.height}
                    </span>
                  )}
                  <span className="font-mono">{active.mime_type}</span>
                </DialogDescription>
              </DialogHeader>

              <div className="relative flex max-h-[68vh] min-h-[260px] items-center justify-center overflow-auto bg-slate-950/[0.03] p-4">
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img
                  src={resolveImageURL(active.url)}
                  alt={active.alt || `文档图片 ${active.index}`}
                  className="max-h-[62vh] max-w-full rounded-lg object-contain shadow-sm ring-1 ring-slate-200"
                />
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-100 bg-white px-5 py-3">
                <div className="flex items-center gap-1.5">
                  {images.length > 1 && (
                    <>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => step(-1)}
                        aria-label="上一张图片"
                      >
                        <ChevronLeft className="size-4" />
                        上一张
                      </Button>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => step(1)}
                        aria-label="下一张图片"
                      >
                        下一张
                        <ChevronRight className="size-4" />
                      </Button>
                      <span className="tabular-nums ml-1 text-xs text-slate-500">
                        {(activeIndex ?? 0) + 1} / {images.length}
                      </span>
                    </>
                  )}
                </div>
                <a
                  href={resolveImageURL(active.url)}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 px-3 py-1.5 text-xs font-medium text-slate-700 transition hover:bg-slate-50"
                >
                  <ExternalLink className="size-3.5" />
                  新窗口打开原图
                </a>
              </div>
            </>
          )}
        </DialogContent>
      </Dialog>
    </div>
  );
}
