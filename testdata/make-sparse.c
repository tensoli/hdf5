/* Independent partial allocation with a v1 chunk B-tree. */
#include <hdf5.h>
#include <stdio.h>

#define CHECK(test) do { if (!(test)) { fprintf(stderr, "%s\n", #test); return 1; } } while (0)

int main(int argc, char **argv) {
    CHECK(argc == 2);
    hid_t access = H5Pcreate(H5P_FILE_ACCESS);
    CHECK(H5Pset_libver_bounds(access, H5F_LIBVER_V18, H5F_LIBVER_V18) >= 0);
    hid_t file = H5Fcreate(argv[1], H5F_ACC_TRUNC, H5P_DEFAULT, access);
    hsize_t n = 9, chunk = 2, start = 2, stride = 4, count = 2, length = 4;
    int fill = -7, values[] = {11, 12, 23, 24};
    hid_t space = H5Screate_simple(1, &n, NULL);
    hid_t mem = H5Screate_simple(1, &length, NULL);
    hid_t props = H5Pcreate(H5P_DATASET_CREATE);
    CHECK(H5Pset_chunk(props, 1, &chunk) >= 0);
    CHECK(H5Pset_fill_value(props, H5T_NATIVE_INT, &fill) >= 0);
    hid_t ds = H5Dcreate2(file, "data", H5T_STD_I32BE, space, H5P_DEFAULT, props, H5P_DEFAULT);
    CHECK(H5Sselect_hyperslab(space, H5S_SELECT_SET, &start, &stride, &count, &chunk) >= 0);
    CHECK(H5Dwrite(ds, H5T_NATIVE_INT, mem, space, H5P_DEFAULT, values) >= 0);
    CHECK(H5Dget_storage_size(ds) == sizeof(values));
    CHECK(H5Dclose(ds) >= 0 && H5Sclose(mem) >= 0 && H5Sclose(space) >= 0);
    CHECK(H5Pclose(props) >= 0 && H5Pclose(access) >= 0 && H5Fclose(file) >= 0);
    return 0;
}
