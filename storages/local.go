package storages

import (
    "fmt"
    "image/jpeg"
    "io"
    "mime/multipart"
    "os"
)

func (base *StorageBase) localUpload(contentTypeData FileData, scaled int, file multipart.File) (err error) {
    filePath := contentTypeData.StoragePath + contentTypeData.Filename

    // O_EXCL: never write into a file that already exists (it belongs to another record)
    out, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0640)
    if err != nil {
        return fmt.Errorf("file not created, err := %s", err.Error())
    }

    defer func() {
        if closeErr := out.Close(); err == nil {
            err = closeErr
        }
        if err != nil {
            _ = os.Remove(filePath)
        }
    }()

    if contentTypeData.IsImage {
        // encode all image.Image to jpeg
        // change all image mime to image/jpegjpeg
        var opt jpeg.Options
        opt.Quality = scaled
        err = jpeg.Encode(out, contentTypeData.ImageFile, &opt)
        if err != nil {
            return fmt.Errorf("encode image failed, err := %s", err.Error())
        }
    } else {
        _, err = io.Copy(out, file)
        if err != nil {
            return fmt.Errorf("error upload file to local, err := %s", err.Error())
        }
    }

    return err
}

func (base *StorageBase) localGetFile(storageType, storagePath, filename string) (files *os.File, err error) {
    filePath := base.localPath + "/" + storageType + "/" + storagePath + filename
    file, err := os.Open(filePath)
    if err != nil {
        return nil, fmt.Errorf("error open file, %s", err.Error())
    }

    return file, nil
}
