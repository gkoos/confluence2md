# The Eris Platform

Tools that together form a local-first knowledge pipeline — from raw sources to AI-queryable search.

## Overview

| Tool | Role |
|------|------|
| [`confluence2md`](https://github.com/gkoos/confluence2md) | Crawls Confluence and exports pages as local Markdown files |
| [`eris`](https://github.com/gkoos/eris) | Indexes `confluence2md` exports, folders of Markdown/text files and PDF/Office/RTF documents into a searchable SQLite database |
| [`eris-mcp`](https://github.com/gkoos/eris/blob/main/docs/mcp.md) | Exposes the index to AI clients via the Model Context Protocol |

## Architecture

![Platform diagram](platform.svg)

## Data Flow

### 1. Collect — `confluence2md`, folders and documents

`confluence2md` authenticates to Confluence via the REST API, fetches pages and attachments, converts HTML to Markdown, and writes one `.md` file per page with stable filenames and deterministic YAML front matter. It produces a `metadata.json` link graph and an `index.md` start page.

Content does not have to come from Confluence: any folder of Markdown or text files is indexed as a `files` source, and PDF, Word, OpenDocument, PowerPoint, Excel and RTF documents are read by the built-in extractors.

### 2. Index — `eris`

Reads one or more sources, chunks each document, computes vector embeddings, builds FTS tables, and stores everything in a single local SQLite file. Supports lexical (BM25), vector (cosine), and hybrid retrieval. Can also be used as a Go library via its public `indexerapi` package.

### 3. Serve — `eris-mcp`

Wraps `eris` as a stdio MCP server. Receives search queries from any MCP-compatible AI client (VS Code Copilot, Claude Code, OpenAI Codex, etc.), queries the SQLite index with hybrid retrieval, and returns ranked results with score metadata.

## Quick Start

```bash
# 1. Crawl your Confluence space (optional — folders and documents work without it)
confluence2md --config config.yaml

# 2. Build the search index
eris index ./output

# 3. Configure your AI client to use the MCP server
#    (see https://github.com/gkoos/eris/blob/main/docs/mcp.md for VS Code / Claude Code setup)
```

## Repository Links

- [confluence2md](https://github.com/gkoos/confluence2md) — crawler and converter
- [eris](https://github.com/gkoos/eris) — hybrid search indexer
- [eris-mcp](https://github.com/gkoos/eris/blob/main/docs/mcp.md) — MCP server for AI clients
