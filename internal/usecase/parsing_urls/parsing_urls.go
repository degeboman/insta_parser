package parsing_urls

import (
	"context"
	"fmt"
	"inst_parser/internal/constants"
	"inst_parser/internal/models"
	"log/slog"
	"strings"
)

type Usecase struct {
	logger                    *slog.Logger
	urlsProvider              UrlsProvider
	trackerService            TrackerService
	dataInserter              DataInserter
	instagramReelInfoProvider InstagramReelInfoProvider
	vkInfoProvider            VKInfoProvider
	youtubeShortInfoProvider  YoutubeShortInfoProvider
	tiktokVideoInfoProvider   TiktokVideoInfoProvider
	postgresProvider          PostgresProvider
}

func NewUsecase(
	logger *slog.Logger,
	urlsProvider UrlsProvider,
	dataInserter DataInserter,
	instagramReelInfoProvider InstagramReelInfoProvider,
	vkInfoProvider VKInfoProvider,
	trackerService TrackerService,
	youtubeShortInfoProvider YoutubeShortInfoProvider,
	tiktokVideoInfoProvider TiktokVideoInfoProvider,
	postgresProvider PostgresProvider,
) *Usecase {
	return &Usecase{
		logger:                    logger,
		urlsProvider:              urlsProvider,
		dataInserter:              dataInserter,
		instagramReelInfoProvider: instagramReelInfoProvider,
		vkInfoProvider:            vkInfoProvider,
		trackerService:            trackerService,
		youtubeShortInfoProvider:  youtubeShortInfoProvider,
		tiktokVideoInfoProvider:   tiktokVideoInfoProvider,
		postgresProvider:          postgresProvider,
	}
}

type (
	UrlsProvider interface {
		FindUrls(
			isSelected bool,
			parsingTypes []models.ParsingType,
			sheetName, spreadsheetID string,
		) ([]*models.UrlInfo, error)

		FindUrlsV2(
			isSelected bool,
			parsingTypes []models.ParsingType,
			sheetName, spreadsheetID string,
		) ([]*models.UrlInfo, error)
	}

	TrackerService interface {
		EnsureProgressSheet(spreadsheetID string) error
		StartParsing(spreadsheetID string, tableName string, totalURLs int) (int, error)
		UpdateProgress(spreadsheetID string, count, row, progress int) (err error)
		FinishParsing(spreadsheetID string, row int, errMsg string) error
	}

	VKInfoProvider interface {
		ClipInfo(ownerID, clipID int) (*models.VKClipInfo, error)
		PostInfo(postID string) (*models.VKClipInfo, error)
	}

	InstagramReelInfoProvider interface {
		GetInstagramReelInfo(reelURL string) (*models.RealTimeScraperMediaInfoResponse, error)
	}

	YoutubeShortInfoProvider interface {
		YoutubeShortInfo(shortID string) (*models.YoutubeShortInfoApiResponse, error)
	}

	TiktokVideoInfoProvider interface {
		GetTiktokVideoInfo(url string) (*models.TikTokVideoApiResponse, error)
	}

	DataSaver interface {
		CreateOrUpdateBatch(
			ctx context.Context,
			rows []*models.ResultRowUrl,
		) error
	}

	DataInserter interface {
		InsertData(
			spreadsheetID,
			sheetName,
			rangeData string,
			data [][]interface{},
		) error

		InsertDataV2(
			spreadsheetID,
			sheetName,
			rangeData string,
			data [][]interface{},
		) error

		InsertDataWithClear(
			spreadsheetID,
			sheetName,
			rangeData string,
			data [][]interface{},
		) error
	}

	PostgresProvider interface {
		GetAll(ctx context.Context, spreadsheetID string) ([]*models.ResultRowUrl, error)
		CreateOrUpdateBatch(ctx context.Context, rows []*models.ResultRowUrl) error
		GetMostViewed(ctx context.Context, spreadsheetID string, minViews int64) ([]*models.ResultRowUrl, error)
	}
)

const batchSize = 50

func (u *Usecase) ParseUrls(
	isSelected bool,
	sheetName, spreadsheetID string,
) {
	var err error
	u.logger.Info("ParseUrls started",
		slog.String("spreadsheet_id", spreadsheetID),
		slog.String("sheet_name", sheetName),
	)
	defer u.logger.Info("ParseUrls finished",
		slog.String("spreadsheet_id", spreadsheetID),
		slog.String("sheet_name", sheetName),
	)

	if err = u.trackerService.EnsureProgressSheet(spreadsheetID); err != nil {
		u.logger.Error("Failed to ensure progress sheet",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}

	var progressRow int
	progressRow, err = u.trackerService.StartParsing(spreadsheetID, sheetName, 0)
	if err != nil {
		u.logger.Error("Error starting progress tracking",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}
	defer func() {
		var errMsg string
		if err != nil {
			errMsg = err.Error()
		}
		if err = u.trackerService.FinishParsing(spreadsheetID, progressRow, errMsg); err != nil {
			u.logger.Error("Error finishing progress tracking",
				slog.String("err", err.Error()),
			)
		}
	}()

	var urls []*models.UrlInfo
	urls, err = u.urlsProvider.FindUrls(
		isSelected,
		[]models.ParsingType{
			models.InstagramParsingType,
			models.VKGroupParsingType,
			models.YoutubeParsingType,
			models.TiktokParsingType,
		},
		sheetName,
		spreadsheetID,
	)
	if err != nil {
		u.logger.Error("Failed to find urls",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
		return
	}

	if len(urls) == 0 {
		u.logger.Warn("Not found urls for parsing",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
		)
		return
	}

	if err = u.trackerService.UpdateProgress(spreadsheetID, len(urls), progressRow, 0); err != nil {
		u.logger.Error("Error updating progress",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}

	results := make([]*models.ResultRowUrl, 0, len(urls))

	var processedCount int
	for i := 0; i < len(urls); i += batchSize {
		end := i + batchSize
		if end > len(urls) {
			end = len(urls)
		}

		batch := urls[i:end]
		batchResults := u.processBatchUrl(spreadsheetID, batch)
		results = append(results, batchResults...)

		processedCount += len(batch)

		if err = u.trackerService.UpdateProgress(spreadsheetID, 0, progressRow, processedCount); err != nil {
			u.logger.Error("Error updating progress",
				slog.String("spreadsheet_id", spreadsheetID),
				slog.String("sheet_name", sheetName),
				slog.String("err", err.Error()),
			)
		}
	}

	if err = u.postgresProvider.CreateOrUpdateBatch(
		context.Background(),
		results,
	); err != nil {
		u.logger.Error("Error creating or updating batch",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}

	if err = u.dataInserter.InsertData(
		spreadsheetID,
		constants.DataTable,
		"A:I",
		models.ResultRowsToInterface(results),
	); err != nil {
		u.logger.Error("ParsingUrls URLs returned an error",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
		return
	}
}

func (u *Usecase) ParseUrlsV2(
	isSelected bool,
	sheetName, spreadsheetID string,
) {
	var err error
	u.logger.Info("ParseUrlsV2 started",
		slog.String("spreadsheet_id", spreadsheetID),
		slog.String("sheet_name", sheetName),
	)
	defer u.logger.Info("ParseUrls finished",
		slog.String("spreadsheet_id", spreadsheetID),
		slog.String("sheet_name", sheetName),
	)

	if err = u.trackerService.EnsureProgressSheet(spreadsheetID); err != nil {
		u.logger.Error("Failed to ensure progress sheet",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}

	var progressRow int
	progressRow, err = u.trackerService.StartParsing(spreadsheetID, sheetName, 0)
	if err != nil {
		u.logger.Error("Error starting progress tracking",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}
	defer func() {
		var errMsg string
		if err != nil {
			errMsg = err.Error()
		}
		if err = u.trackerService.FinishParsing(spreadsheetID, progressRow, errMsg); err != nil {
			u.logger.Error("Error finishing progress tracking",
				slog.String("err", err.Error()),
			)
		}
	}()

	var urls []*models.UrlInfo
	urls, err = u.urlsProvider.FindUrlsV2(
		isSelected,
		[]models.ParsingType{
			models.InstagramParsingType,
			models.VKGroupParsingType,
			models.YoutubeParsingType,
			models.TiktokParsingType,
		},
		sheetName,
		spreadsheetID,
	)
	if err != nil {
		u.logger.Error("Failed to find urls",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
		return
	}

	if len(urls) == 0 {
		u.logger.Warn("Not found urls for parsing",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
		)
		return
	}

	if err = u.trackerService.UpdateProgress(spreadsheetID, len(urls), progressRow, 0); err != nil {
		u.logger.Error("Error updating progress",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}

	results := make([]*models.ResultRowUrl, 0, len(urls))

	var processedCount int
	for i := 0; i < len(urls); i += batchSize {
		end := i + batchSize
		if end > len(urls) {
			end = len(urls)
		}

		batch := urls[i:end]
		batchResults := u.processBatchUrl(spreadsheetID, batch)
		results = append(results, batchResults...)

		processedCount += len(batch)

		if err = u.trackerService.UpdateProgress(spreadsheetID, 0, progressRow, processedCount); err != nil {
			u.logger.Error("Error updating progress",
				slog.String("spreadsheet_id", spreadsheetID),
				slog.String("sheet_name", sheetName),
				slog.String("err", err.Error()),
			)
		}
	}

	if err = u.postgresProvider.CreateOrUpdateBatch(
		context.Background(),
		results,
	); err != nil {
		u.logger.Error("Error creating or updating batch",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", sheetName),
			slog.String("err", err.Error()),
		)
	}

	for _, v := range results {
		if v == nil {
			continue
		}
		if err = u.dataInserter.InsertDataV2(
			spreadsheetID,
			sheetName,
			fmt.Sprintf("%s%d:%s%d", constants.ColumnViewsIndex, v.RowIndex, constants.ColumnDescriptionIndex, v.RowIndex),
			models.ResultRowsToInterfaceV2(v),
		); err != nil {
			u.logger.Error("ParsingUrls URLs returned an error",
				slog.String("spreadsheet_id", spreadsheetID),
				slog.String("sheet_name", sheetName),
				slog.String("err", err.Error()),
			)
			return
		}
	}
}

func (u *Usecase) ClipMoneyParseUrl(
	url string,
) (*models.ResultRowUrl, error) {
	u.logger.Info("ClipMoneyParseUrl started")
	defer u.logger.Info("ClipMoneyParseUrl finished")

	result, err := u.processUrl(url)
	if err != nil {
		u.logger.Error("Error processing url",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)
	}

	return result, err
}

// processBatchUrl парсит пачку URL и возвращает только валидные (не-nil)
// результаты. Раньше здесь использовался make([]*T, len(urls)) + индексация,
// из-за чего при continue/ошибке в срезе оставались nil-элементы, которые
// затем попадали в CreateOrUpdateBatch и вызывали nil pointer dereference.
func (u *Usecase) processBatchUrl(
	spreadsheetID string,
	urls []*models.UrlInfo,
) []*models.ResultRowUrl {
	results := make([]*models.ResultRowUrl, 0, len(urls))

	for _, url := range urls {
		if url == nil {
			u.logger.Warn("Nil url info, skipping")
			continue
		}

		var resultRow *models.ResultRowUrl
		switch models.ParsingTypeByUrl(url.URL) {
		case models.InstagramParsingType:
			resultRow = u.parseInstagram(url.URL)
		case models.VKGroupParsingType:
			resultRow = u.parseVK(url.URL)
		case models.YoutubeParsingType:
			resultRow = u.parseYoutubeShort(url.URL)
		case models.TiktokParsingType:
			resultRow = u.ParseTiktokVideo(url.URL)
		default:
			u.logger.Warn("Unsupported URL type",
				slog.String("url", url.URL),
			)
			continue
		}

		if resultRow == nil {
			u.logger.Warn("Nil result row, skipping",
				slog.String("url", url.URL),
			)
			continue
		}
		resultRow.SpreadsheetID = spreadsheetID
		resultRow.RowIndex = url.RowIndex
		results = append(results, resultRow)
	}

	return results
}

func (u *Usecase) processUrl(
	url string,
) (*models.ResultRowUrl, error) {
	var resultRow *models.ResultRowUrl
	switch models.ParsingTypeByUrl(url) {
	case models.InstagramParsingType:
		resultRow = u.parseInstagram(url)
	case models.VKGroupParsingType:
		resultRow = u.parseVK(url)
	case models.YoutubeParsingType:
		resultRow = u.parseYoutubeShort(url)
	case models.TiktokParsingType:
		resultRow = u.ParseTiktokVideo(url)
	default:
		return nil, fmt.Errorf("unsupported URL type: %s", models.ParsingTypeByUrl(url))
	}

	return resultRow, nil
}

func (u *Usecase) parseInstagram(url string) *models.ResultRowUrl {
	data, err := u.instagramReelInfoProvider.GetInstagramReelInfo(url)
	if err != nil {
		u.logger.Warn("Error fetching instagram data",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	resultRow, err := models.ProcessInstagramResponse(data, url, false)
	if err != nil {
		u.logger.Error("Error processing instagram response",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)
		// Раньше здесь возвращался nil, который потом разыменовывался
		// в CreateOrUpdateBatch и приводил к панике.
		return models.EmptyResultRow(url)
	}

	return resultRow
}

func (u *Usecase) parseVK(url string) *models.ResultRowUrl {
	if strings.Contains(url, "wall") {
		return u.parseVkWall(url)
	}

	if strings.Contains(url, "clip") {
		return u.parseVkClip(url)
	}

	return nil
}

func (u *Usecase) parseVkClip(url string) *models.ResultRowUrl {
	ownerID, clipID, err := models.ParseVkClipURL(url)
	if err != nil {
		u.logger.Error("Error parsing vk clip url",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	result, err := u.vkInfoProvider.ClipInfo(ownerID, clipID)
	if err != nil {
		u.logger.Error("Error getting clip info",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	if result == nil {
		u.logger.Error("Nil clip info returned",
			slog.String("url", url),
		)
		return models.EmptyResultRow(url)
	}

	if result.PostID != 0 && result.ErID == "" {
		postResult, err := u.vkInfoProvider.PostInfo(fmt.Sprintf("%d_%d", ownerID, result.PostID))
		if err != nil {
			u.logger.Error("Error getting post info",
				slog.String("url", url),
				slog.Int("post_id", result.PostID),
				slog.String("err", err.Error()),
			)
		} else if postResult != nil {
			// Защита от nil: если PostInfo вернул (nil, nil) или ошибку,
			// разыменование postResult.ErID дало бы вторую панику.
			result.ErID = postResult.ErID
		}
	}

	return models.ProcessVKClipInfoToResultRow(url, result)
}

func (u *Usecase) parseVkWall(url string) *models.ResultRowUrl {
	postID, err := models.ExtractVKPostID(url)
	if err != nil {
		u.logger.Error("Error extracting post ID",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	result, err := u.vkInfoProvider.PostInfo(postID)
	if err != nil {
		u.logger.Error("Error getting post info",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	if result == nil {
		u.logger.Error("Nil post info returned",
			slog.String("url", url),
		)
		return models.EmptyResultRow(url)
	}

	return models.ProcessVKClipInfoToResultRow(url, result)
}

func (u *Usecase) parseYoutubeShort(url string) *models.ResultRowUrl {
	shortID, ok := models.ExtractYouTubeShortsID(url)
	if !ok {
		u.logger.Error("failed to extract youtube short id from url",
			slog.String("url", url),
		)
		return models.EmptyResultRow(url)
	}

	result, err := u.youtubeShortInfoProvider.YoutubeShortInfo(shortID)
	if err != nil {
		u.logger.Error("Error getting youtube short info",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	if result == nil {
		u.logger.Error("Nil youtube short info returned",
			slog.String("url", url),
		)
		return models.EmptyResultRow(url)
	}

	return result.ToResultRow(url)
}

func (u *Usecase) ParseTiktokVideo(url string) *models.ResultRowUrl {
	info, err := u.tiktokVideoInfoProvider.GetTiktokVideoInfo(url)
	if err != nil {
		u.logger.Error("Error getting tiktok video info",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)

		return models.EmptyResultRow(url)
	}

	if info == nil {
		u.logger.Error("Nil tiktok video info returned",
			slog.String("url", url),
		)
		return models.EmptyResultRow(url)
	}

	result, err := info.Data.ToResultRow(url)
	if err != nil {
		u.logger.Error("Error getting tiktok video info",
			slog.String("url", url),
			slog.String("err", err.Error()),
		)
		return models.EmptyResultRow(url)
	}

	if result == nil {
		return models.EmptyResultRow(url)
	}

	return result
}

func (u *Usecase) GetUniqueUrls(spreadsheetID string) error {
	urls, err := u.postgresProvider.GetAll(context.Background(), spreadsheetID)
	if err != nil {
		return err
	}

	if err = u.dataInserter.InsertDataWithClear(
		spreadsheetID,
		"Уникальные ссылки 2",
		"B2",
		models.ResultRowsUniqueToInterface(urls),
	); err != nil {
		u.logger.Error("ParsingUrls URLs returned an error",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", "Уникальные ссылки"),
			slog.String("err", err.Error()),
		)
		return err
	}

	return nil
}

func (u *Usecase) GetMostViewed(spreadsheetID string) error {
	urls, err := u.postgresProvider.GetMostViewed(context.Background(), spreadsheetID, 1000)
	if err != nil {
		return err
	}

	if err = u.dataInserter.InsertDataWithClear(
		spreadsheetID,
		"Залетевшие ролики 2",
		"B2",
		models.ResultRowsUniqueToInterface(urls),
	); err != nil {
		u.logger.Error("ParsingUrls URLs returned an error",
			slog.String("spreadsheet_id", spreadsheetID),
			slog.String("sheet_name", ""),
			slog.String("err", err.Error()),
		)
		return err
	}

	return nil
}
